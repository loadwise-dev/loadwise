// payment-missing-idempotency-key for Stripe's REST API called without the SDK: a global `fetch` or
// default `axios` POST to an endpoint that moves money, whose headers carry no `Idempotency-Key`.
import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../../security/bindings.js';
import {
  constInitializer,
  effectiveProperty,
  isUnshadowedGlobal,
  staticPropertyName,
} from '../../shared/analysis/ast-semantics.js';
import { resolvedSymbol, stringValue } from '../schema/ts-helpers.js';
import {
  precedingAxiosInterceptorRemovesKey,
  precedingAxiosPostDefaultSetsLiteralKey,
  idempotencyKeyHeader,
} from './axios-idempotency-interceptors.js';
import { isDefaultAxios } from './axios-timeout-defaults.js';
import { isGlobalFetch } from './http-timeouts.js';
import type { CallExpression, Expression, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const RULE_ID = 'payment-missing-idempotency-key';
// The endpoints behind the SDK calls the rule checks: creating a payment intent, charge, refund,
// transfer, payout, subscription or top-up, and reversing a transfer.
const stripeAuthority = /^https:\/\/api\.stripe\.com(?=\/)/i;
const stripeMoneyEndpoint =
  /^\/v1\/(payment_intents|charges|refunds|transfers|payouts|subscriptions|topups|transfers\/[^/?#]+\/reversals)\/?(?:[?#].*)?$/;
const transferReversal = /^transfers\//;
// Stands in for a template substitution. It holds no `/`, so a substituted id stays one path segment.
const substitution = 'id';
const axiosConfigMethods = new Set(['request']);
const axiosHeaderBuckets = new Set(['common', 'post']);
const cryptoModules = new Set(['node:crypto', 'crypto']);
const constantKeyHeader = Symbol('constant Idempotency-Key');
type KeyHeader = boolean | string | typeof constantKeyHeader | undefined;

function constantValue(expression: Expression, checker: CheckerAdapter): Expression | undefined {
  let value = expression;
  const visited = new Set<Expression>();
  while (ts.isIdentifier(value) || ts.isPropertyAccessExpression(value)) {
    if (visited.has(value)) return;
    visited.add(value);
    const symbol = resolvedSymbol(value, checker);
    const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
    if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return value;
    if (!hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) return value;
    value = ts.skipOuterExpressions(declaration.initializer);
  }
  return value;
}

// The URL a string, a template or a `const` holding one spells, with substitutions as `id`.
function staticUrl(node: Expression | undefined, checker: CheckerAdapter): string | undefined {
  let value = node && ts.skipOuterExpressions(node);
  if (value && (ts.isIdentifier(value) || ts.isPropertyAccessExpression(value))) value = constantValue(value, checker);
  if (!value) return;
  if (ts.isStringLiteralLike(value)) return value.text;
  if (ts.isTemplateExpression(value))
    return value.head.text + value.templateSpans.map((span) => substitution + span.literal.text).join('');
}

// The money-moving Stripe endpoint a URL names, as `/v1/charges`.
function moneyEndpoint(url: Expression | undefined, checker: CheckerAdapter): string | undefined {
  const text = staticUrl(url, checker);
  const authority = text && stripeAuthority.exec(text);
  if (!authority) return;
  const resource = stripeMoneyEndpoint.exec(text.slice(authority[0].length))?.[1];
  if (!resource) return;
  return `/v1/${transferReversal.test(resource) ? 'transfers/{id}/reversals' : resource}`;
}

function staticStringProperty(object: ObjectLiteralExpression, key: string): string | undefined {
  const property = effectiveProperty(object, key);
  if (!property || property === 'unknown' || !ts.isPropertyAssignment(property)) return;
  const value = ts.skipOuterExpressions(property.initializer);
  return ts.isStringLiteralLike(value) ? value.text : undefined;
}

function axiosOmitsHeader(node: Expression, checker: CheckerAdapter): boolean {
  const value = constantValue(ts.skipOuterExpressions(node), checker);
  if (!value) return false;
  return (
    value.kind === ts.SyntaxKind.NullKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    ts.isVoidExpression(value) ||
    isUnshadowedGlobal(value, 'undefined', checker)
  );
}

function tupleMayCarryKey(tuple: Expression): boolean {
  const entry = ts.skipOuterExpressions(tuple);
  if (!ts.isArrayLiteralExpression(entry) || entry.elements.length !== 2) return true;
  const name = stringValue(entry.elements[0]);
  return name === undefined || name.toLowerCase() === idempotencyKeyHeader;
}

// A string literal, or a const holding one, reuses one key for every payment, so Stripe replays
// the first response instead of performing the new operation.
function isConstantKey(node: Expression, checker: CheckerAdapter): boolean {
  const value = constantValue(ts.skipOuterExpressions(node), checker);
  return value !== undefined && ts.isStringLiteralLike(value);
}

function objectCarriesIdempotencyKey(
  values: ObjectLiteralExpression,
  transport: 'fetch' | 'axios',
  checker: CheckerAdapter,
  checkAxiosBuckets: boolean,
): KeyHeader {
  for (const property of values.properties.toReversed()) {
    const name = ts.isSpreadAssignment(property) ? undefined : staticPropertyName(property.name);
    if (name === undefined) return true;
    if (name.toLowerCase() === idempotencyKeyHeader) {
      if (!ts.isPropertyAssignment(property)) return name;
      if (transport === 'axios' && axiosOmitsHeader(property.initializer, checker)) return false;
      return isConstantKey(property.initializer, checker) ? constantKeyHeader : name;
    }
    if (checkAxiosBuckets && axiosHeaderBuckets.has(name)) {
      if (!ts.isPropertyAssignment(property)) return true;
      if (axiosOmitsHeader(property.initializer, checker)) continue;
      const bucket = ts.skipOuterExpressions(property.initializer);
      if (!ts.isObjectLiteralExpression(bucket)) return true;
      const nested = objectCarriesIdempotencyKey(bucket, transport, checker, false);
      if (nested) return nested;
    }
  }
}

// Options with dynamic header declarations may carry the key. Axios skips certain explicit
// values when serializing headers, while Fetch accepts a tuple array for its header names.
// Undefined means no request header overrides the key; false means the request leaves it unset
// by assigning an explicit omitted value. A string preserves the header name for value analysis,
// and constantKeyHeader marks a key that is the same for every operation.
function idempotencyHeader(post: StripePost, checker: CheckerAdapter): KeyHeader {
  if (!post.options) return;
  const config = ts.skipOuterExpressions(post.options);
  if (!ts.isObjectLiteralExpression(config)) return true;
  const headers = effectiveProperty(config, 'headers');
  if (!headers) return;
  if (headers === 'unknown' || !ts.isPropertyAssignment(headers)) return true;
  const values = ts.skipOuterExpressions(headers.initializer);
  if (post.transport === 'fetch') {
    const resolved = (ts.isIdentifier(values) && constInitializer(values, checker)) || values;
    if (ts.isVoidExpression(resolved) || isUnshadowedGlobal(resolved, 'undefined', checker)) return;
    if (ts.isArrayLiteralExpression(values)) return values.elements.some(tupleMayCarryKey) || undefined;
  }
  if (!ts.isObjectLiteralExpression(values)) return true;
  return objectCarriesIdempotencyKey(values, post.transport, checker, post.transport === 'axios');
}

// The endpoint and options of a POST to a money-moving Stripe endpoint, from the call's syntax only.
interface StripePost {
  endpoint: string;
  transport: 'fetch' | 'axios';
  options: Expression | undefined;
}

// `fetch(url, { method: 'POST', headers })`.
function fetchPost(call: CallExpression, checker: CheckerAdapter): StripePost | undefined {
  const [url, init] = call.arguments;
  const options = init && ts.skipOuterExpressions(init);
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  if (staticStringProperty(options, 'method')?.toUpperCase() !== 'POST') return;
  const endpoint = moneyEndpoint(url, checker);
  return endpoint ? { endpoint, transport: 'fetch', options } : undefined;
}

// `axios(config)` and `axios.request(config)` with `{ method: 'post', url, headers }`.
function axiosConfigPost(call: CallExpression, checker: CheckerAdapter): StripePost | undefined {
  const config = call.arguments.length === 1 ? ts.skipOuterExpressions(call.arguments[0]) : undefined;
  if (!config || !ts.isObjectLiteralExpression(config)) return;
  if (staticStringProperty(config, 'method')?.toUpperCase() !== 'POST') return;
  const url = effectiveProperty(config, 'url');
  if (!url || url === 'unknown' || !ts.isPropertyAssignment(url)) return;
  const endpoint = moneyEndpoint(url.initializer, checker);
  return endpoint ? { endpoint, transport: 'axios', options: config } : undefined;
}

// `axios.post(url, data, config)`, `axios.request(config)`.
function axiosMethodPost(call: CallExpression, method: string, checker: CheckerAdapter): StripePost | undefined {
  if (axiosConfigMethods.has(method)) return axiosConfigPost(call, checker);
  if (method !== 'post') return;
  const endpoint = moneyEndpoint(call.arguments[0], checker);
  return endpoint ? { endpoint, transport: 'axios', options: call.arguments[2] } : undefined;
}

// The call's shape is checked before its receiver, since resolving a receiver's type costs more.
function stripePost(call: CallExpression, context: PerformanceRuleContext): StripePost | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee) && callee.text === 'fetch') {
    const post = fetchPost(call, context.checker);
    return post && isGlobalFetch(callee, context) ? post : undefined;
  }
  if (ts.isIdentifier(callee)) {
    const post = axiosConfigPost(call, context.checker);
    return post && isDefaultAxios(callee, context) ? post : undefined;
  }
  if (!ts.isPropertyAccessExpression(callee)) return;
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (callee.name.text === 'fetch' && isUnshadowedGlobal(receiver, 'globalThis', context.checker))
    return fetchPost(call, context.checker);
  const post = ts.isIdentifier(receiver) ? axiosMethodPost(call, callee.name.text, context.checker) : undefined;
  return post && ts.isIdentifier(receiver) && isDefaultAxios(receiver, context) ? post : undefined;
}

function explicitHeaderValue(options: Expression | undefined, name: string): Expression | undefined {
  const config = options && ts.skipOuterExpressions(options);
  if (!config || !ts.isObjectLiteralExpression(config)) return;
  const headers = effectiveProperty(config, 'headers');
  if (!headers || headers === 'unknown' || !ts.isPropertyAssignment(headers)) return;
  const entries = ts.skipOuterExpressions(headers.initializer);
  if (!ts.isObjectLiteralExpression(entries)) return;
  const entry = effectiveProperty(entries, name);
  if (entry && entry !== 'unknown' && ts.isPropertyAssignment(entry)) return ts.skipOuterExpressions(entry.initializer);
}

function generatesUuid(value: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(value) || value.arguments.length > 0) return false;
  const callee = ts.skipOuterExpressions(value.expression);
  if (ts.isPropertyAccessExpression(callee)) {
    if (callee.name.text !== 'randomUUID') return false;
    const receiver = ts.skipOuterExpressions(callee.expression);
    const origin = importedFrom(receiver, checker);
    return (
      isUnshadowedGlobal(receiver, 'crypto', checker) || (origin?.exported === '*' && cryptoModules.has(origin.module))
    );
  }
  const origin = importedFrom(callee, checker);
  return origin?.exported === 'randomUUID' && cryptoModules.has(origin.module);
}

function retryCallbackCanRegenerateKey(
  call: CallExpression,
  options: Expression | undefined,
  headerName: string,
  checker: CheckerAdapter,
): boolean {
  const key = explicitHeaderValue(options, headerName);
  const generator = key && constantValue(key, checker);
  if (!generator || !generatesUuid(generator, checker)) return false;
  const handler = ts.findAncestor(call.parent, ts.isFunctionLike);
  if (!handler || handler !== ts.findAncestor(generator.parent, ts.isFunctionLike)) return false;
  const owner = handler.parent;
  if (!ts.isCallExpression(owner) || owner.arguments[0] !== handler || owner.arguments.length > 2) return false;
  const retryOptions = owner.arguments[1] && ts.skipOuterExpressions(owner.arguments[1]);
  if (retryOptions && (!ts.isObjectLiteralExpression(retryOptions) || retryOptions.properties.length > 0)) return false;
  const binding = importedFrom(owner.expression, checker);
  return binding?.module === 'p-retry' && binding.exported === 'default';
}

function checkRawHttpPaymentIdempotency(call: CallExpression, context: PerformanceRuleContext): void {
  if (call.arguments.length === 0 || call.arguments.some(ts.isSpreadElement)) return;
  const post = stripePost(call, context);
  if (!post) return;
  const header = idempotencyHeader(post, context.checker);
  const defaulted =
    post.transport === 'axios' &&
    header === undefined &&
    precedingAxiosPostDefaultSetsLiteralKey(call, context.checker);
  if (header || defaulted) {
    const headerName = typeof header === 'string' ? header : undefined;
    if (post.transport === 'axios' && precedingAxiosInterceptorRemovesKey(call, context.checker)) {
      context.report(
        call,
        RULE_ID,
        `The preceding Axios request interceptor removes the Idempotency-Key before \`POST ${post.endpoint}\`. Retain the key so retries reuse the same operation ID.`,
        'Other Axios interceptors or configuration may restore the header. Verify the effective request before changing it.',
      );
    } else if (header === constantKeyHeader || defaulted) {
      context.report(
        call,
        RULE_ID,
        `\`POST ${post.endpoint}\` sends the same \`Idempotency-Key\` for every payment, so Stripe replays the first response instead of performing the new operation. The key must be unique per operation; derive it from a stable order or attempt id.`,
      );
    } else if (headerName && retryCallbackCanRegenerateKey(call, post.options, headerName, context.checker)) {
      context.report(
        call,
        RULE_ID,
        'This Stripe request generates its Idempotency-Key inside the retry callback. Generate the key before the callback so each attempt repeats the same operation ID.',
        'The duplicate-operation risk applies if a previous attempt reached Stripe before the callback ran again.',
      );
    }
    return;
  }
  context.report(
    call,
    RULE_ID,
    post.transport === 'axios'
      ? `\`POST ${post.endpoint}\` to Stripe has no request-level \`Idempotency-Key\`. A retry can move money twice if the effective request omits the key; use a stable order or attempt id.`
      : `\`POST ${post.endpoint}\` to the Stripe API moves money without an \`Idempotency-Key\` header, so a retried request after a timeout can charge, refund or pay out twice. Send an \`Idempotency-Key\` header derived from a stable order or attempt id.`,
    post.transport === 'axios'
      ? 'Verify the effective header if Axios defaults or request interceptors supply it.'
      : undefined,
  );
}

export { checkRawHttpPaymentIdempotency };
