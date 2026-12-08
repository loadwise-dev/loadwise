// payment-missing-idempotency-key for Stripe's REST API called without the SDK: a global `fetch` or
// default `axios` POST to an endpoint that moves money, whose headers carry no `Idempotency-Key`.
import { ts } from '../engine/compiler.js';
import { effectiveProperty, isUnshadowedGlobal, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { initializerOf, resolvedSymbol, stringValue } from '../schema/ts-helpers.js';
import { precedingAxiosInterceptorRemovesKey, idempotencyKeyHeader } from './axios-idempotency-interceptors.js';
import { isDefaultAxios } from './axios-timeout-defaults.js';
import { isGlobalFetch } from './http-timeouts.js';
import type { CallExpression, Expression, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const RULE_ID = 'payment-missing-idempotency-key';
// The endpoints behind the SDK calls the rule checks: creating a payment intent, charge, refund,
// transfer, payout, subscription or top-up, and reversing a transfer.
const stripeMoneyEndpoint =
  /^https:\/\/api\.stripe\.com\/v1\/(payment_intents|charges|refunds|transfers|payouts|subscriptions|topups|transfers\/[^/?#]+\/reversals)\/?(?:[?#].*)?$/;
const transferReversal = /^transfers\//;
// Stands in for a template substitution. It holds no `/`, so a substituted id stays one path segment.
const substitution = 'id';
const axiosConfigMethods = new Set(['request']);

function constUrlValue(expression: Expression, checker: CheckerAdapter): Expression | undefined {
  let value = expression;
  const visited = new Set<Expression>();
  while (ts.isIdentifier(value) || ts.isPropertyAccessExpression(value)) {
    if (visited.has(value)) return;
    visited.add(value);
    const symbol = resolvedSymbol(value, checker);
    const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
    if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
    if (!(declaration.parent.flags & ts.NodeFlags.Const)) return;
    value = ts.skipOuterExpressions(declaration.initializer);
  }
  return value;
}

// The URL a string, a template or a `const` holding one spells, with substitutions as `id`.
function staticUrl(node: Expression | undefined, checker: CheckerAdapter): string | undefined {
  let value = node && ts.skipOuterExpressions(node);
  if (value && ts.isIdentifier(value)) value = constUrlValue(value, checker);
  if (!value) return;
  if (ts.isStringLiteralLike(value)) return value.text;
  if (ts.isTemplateExpression(value))
    return value.head.text + value.templateSpans.map((span) => substitution + span.literal.text).join('');
}

// The money-moving Stripe endpoint a URL names, as `/v1/charges`.
function moneyEndpoint(url: Expression | undefined, checker: CheckerAdapter): string | undefined {
  const resource = stripeMoneyEndpoint.exec(staticUrl(url, checker) ?? '')?.[1];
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
  const expression = ts.skipOuterExpressions(node);
  const value = (ts.isIdentifier(expression) ? initializerOf(expression, checker) : undefined) ?? expression;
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

// Options with dynamic header declarations may carry the key. Axios skips certain explicit
// values when serializing headers, while Fetch accepts a tuple array for its header names.
// Keep an explicit header's spelling for Axios interceptors that use JavaScript property deletion.
function idempotencyHeader(post: StripePost, checker: CheckerAdapter): boolean | string {
  if (!post.options) return false;
  const config = ts.skipOuterExpressions(post.options);
  if (!ts.isObjectLiteralExpression(config)) return true;
  const headers = effectiveProperty(config, 'headers');
  if (!headers) return false;
  if (headers === 'unknown' || !ts.isPropertyAssignment(headers)) return true;
  const values = ts.skipOuterExpressions(headers.initializer);
  if (post.transport === 'fetch' && ts.isArrayLiteralExpression(values)) return values.elements.some(tupleMayCarryKey);
  if (!ts.isObjectLiteralExpression(values)) return true;
  for (const property of values.properties.toReversed()) {
    const name = ts.isSpreadAssignment(property) ? undefined : staticPropertyName(property.name);
    if (name === undefined) return true;
    if (name.toLowerCase() !== idempotencyKeyHeader) continue;
    return post.transport === 'axios' &&
      ts.isPropertyAssignment(property) &&
      axiosOmitsHeader(property.initializer, checker)
      ? false
      : name;
  }
  return false;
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

function checkRawHttpPaymentIdempotency(call: CallExpression, context: PerformanceRuleContext): void {
  if (call.arguments.length === 0 || call.arguments.some(ts.isSpreadElement)) return;
  const post = stripePost(call, context);
  if (!post) return;
  const header = idempotencyHeader(post, context.checker);
  if (header) {
    const headerName = typeof header === 'string' ? header : undefined;
    if (post.transport === 'axios' && precedingAxiosInterceptorRemovesKey(call, context.checker, headerName)) {
      context.report(
        call,
        RULE_ID,
        `The preceding Axios request interceptor removes the Idempotency-Key before \`POST ${post.endpoint}\`. Retain the key so retries reuse the same operation ID.`,
        'Other Axios interceptors or configuration may restore the header. Verify the effective request before changing it.',
      );
    }
    return;
  }
  context.report(
    call,
    RULE_ID,
    `\`POST ${post.endpoint}\` to the Stripe API moves money without an \`Idempotency-Key\` header, so a retried request after a timeout can charge, refund or pay out twice. Send an \`Idempotency-Key\` header derived from a stable order or attempt id.`,
  );
}

export { checkRawHttpPaymentIdempotency };
