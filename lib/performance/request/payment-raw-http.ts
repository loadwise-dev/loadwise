// payment-missing-idempotency-key for Stripe's REST API called without the SDK: a global `fetch` or
// default `axios` POST to an endpoint that moves money, whose headers carry no `Idempotency-Key`.
import { ts } from '../engine/compiler.js';
import { constInitializer, effectiveProperty, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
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
const idempotencyHeader = /^idempotency-key$/i;
const axiosConfigMethods = new Set(['request']);

// The URL a string, a template or a `const` holding one spells, with substitutions as `id`.
function staticUrl(node: Expression | undefined, checker: CheckerAdapter, followConst = true): string | undefined {
  const value = node && ts.skipOuterExpressions(node);
  if (!value) return;
  if (ts.isStringLiteralLike(value)) return value.text;
  if (ts.isTemplateExpression(value))
    return value.head.text + value.templateSpans.map((span) => substitution + span.literal.text).join('');
  const initializer = followConst && ts.isIdentifier(value) ? constInitializer(value, checker) : undefined;
  return initializer && staticUrl(initializer, checker, false);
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

// Whether request options may send an `Idempotency-Key` header. Options or headers that are not an
// object literal (a variable, a `Headers` instance), spreads and computed names may carry it.
function mayCarryIdempotencyKey(options: Expression | undefined): boolean {
  if (!options) return false;
  const config = ts.skipOuterExpressions(options);
  if (!ts.isObjectLiteralExpression(config)) return true;
  const headers = effectiveProperty(config, 'headers');
  if (!headers) return false;
  if (headers === 'unknown' || !ts.isPropertyAssignment(headers)) return true;
  const values = ts.skipOuterExpressions(headers.initializer);
  if (!ts.isObjectLiteralExpression(values)) return true;
  return values.properties.some((property) => {
    const name = ts.isSpreadAssignment(property) ? undefined : staticPropertyName(property.name);
    return name === undefined || idempotencyHeader.test(name);
  });
}

// The endpoint and options of a POST to a money-moving Stripe endpoint, from the call's syntax only.
interface StripePost {
  endpoint: string;
  options: Expression | undefined;
}

// `fetch(url, { method: 'POST', headers })`.
function fetchPost(call: CallExpression, checker: CheckerAdapter): StripePost | undefined {
  const [url, init] = call.arguments;
  const options = init && ts.skipOuterExpressions(init);
  if (!options || !ts.isObjectLiteralExpression(options)) return;
  if (staticStringProperty(options, 'method')?.toUpperCase() !== 'POST') return;
  const endpoint = moneyEndpoint(url, checker);
  return endpoint ? { endpoint, options } : undefined;
}

// `axios(config)` and `axios.request(config)` with `{ method: 'post', url, headers }`.
function axiosConfigPost(call: CallExpression, checker: CheckerAdapter): StripePost | undefined {
  const config = call.arguments.length === 1 ? ts.skipOuterExpressions(call.arguments[0]) : undefined;
  if (!config || !ts.isObjectLiteralExpression(config)) return;
  if (staticStringProperty(config, 'method')?.toUpperCase() !== 'POST') return;
  const url = effectiveProperty(config, 'url');
  if (!url || url === 'unknown' || !ts.isPropertyAssignment(url)) return;
  const endpoint = moneyEndpoint(url.initializer, checker);
  return endpoint ? { endpoint, options: config } : undefined;
}

// `axios.post(url, data, config)`, `axios.request(config)`.
function axiosMethodPost(call: CallExpression, method: string, checker: CheckerAdapter): StripePost | undefined {
  if (axiosConfigMethods.has(method)) return axiosConfigPost(call, checker);
  if (method !== 'post') return;
  const endpoint = moneyEndpoint(call.arguments[0], checker);
  return endpoint ? { endpoint, options: call.arguments[2] } : undefined;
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
  const post = ts.isIdentifier(receiver) ? axiosMethodPost(call, callee.name.text, context.checker) : undefined;
  return post && ts.isIdentifier(receiver) && isDefaultAxios(receiver, context) ? post : undefined;
}

function checkRawHttpPaymentIdempotency(call: CallExpression, context: PerformanceRuleContext): void {
  if (call.arguments.length === 0 || call.arguments.some(ts.isSpreadElement)) return;
  const post = stripePost(call, context);
  if (!post || mayCarryIdempotencyKey(post.options)) return;
  context.report(
    call,
    RULE_ID,
    `\`POST ${post.endpoint}\` to the Stripe API moves money without an \`Idempotency-Key\` header, so a retried request after a timeout can charge, refund or pay out twice. Send an \`Idempotency-Key\` header derived from a stable order or attempt id.`,
  );
}

export { checkRawHttpPaymentIdempotency };
