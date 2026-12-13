// payment-missing-idempotency-key: a payment SDK call that moves money with no idempotency key, so a
// retry after a timeout can charge, capture or refund twice. Each provider is recognized from the
// package that declares the call (or, for the untyped legacy PayPal SDK, from its import).
import { ts } from '../../shared/analysis/compiler.js';
import { isEffectivelySet, staticNullish, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { declaredInPackage } from '../schema/ts-helpers.js';
import { importedFrom } from '../../security/bindings.js';
import type { CallExpression, Expression, Node, PropertyAccessExpression, VariableDeclaration } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const RULE_ID = 'payment-missing-idempotency-key';

const STRIPE_PACKAGES = ['stripe'];
// Calls that repeat their effect when retried. `paymentIntents.confirm/capture` and `invoices.pay`
// are left out: Stripe rejects a second call on an object already in the target state.
const STRIPE_MONEY_CALLS = new Map([
  ['paymentIntents', new Set(['create'])],
  ['charges', new Set(['create'])],
  ['refunds', new Set(['create'])],
  ['transfers', new Set(['create', 'createReversal'])],
  ['payouts', new Set(['create'])],
  ['subscriptions', new Set(['create'])],
  ['topups', new Set(['create'])],
]);

const ADYEN_PACKAGES = ['@adyen/api-library'];
// Method -> index of the request-options argument. Cancels are left out: a second cancel moves no money.
const ADYEN_MONEY_CALLS = new Map([
  ['payments', 1],
  ['captureAuthorisedPayment', 2],
  ['refundCapturedPayment', 2],
]);

const PAYPAL_PACKAGES = ['@paypal/paypal-server-sdk'];
// Partial captures and refunds can repeat. Order capture is left out: PayPal rejects a second capture
// of the same order.
const PAYPAL_MONEY_METHODS = new Set(['captureAuthorizedPayment', 'refundCapturedPayment']);

const PAYPAL_LEGACY_MODULE = '@paypal/checkout-server-sdk';
// Packages that declare the legacy client's `execute`, bundled or from DefinitelyTyped.
const PAYPAL_LEGACY_CLIENT_PACKAGES = [
  PAYPAL_LEGACY_MODULE,
  '@paypal/paypalhttp',
  '@types/paypal__checkout-server-sdk',
  '@types/paypal__paypalhttp',
];
const PAYPAL_LEGACY_MONEY_REQUESTS = new Set(['CapturesRefundRequest', 'AuthorizationsCaptureRequest']);
// Setup calls on a legacy request that cannot set the `PayPal-Request-Id` header.
const PAYPAL_LEGACY_SETUP_METHODS = new Set(['requestBody', 'prefer']);
const PAYPAL_REQUEST_ID_HEADER = 'paypal-request-id';

const retryRisk = 'so a retried request after a timeout can';

// The number of arguments a spread passes: the length of a tuple without rest elements.
function spreadLength(spread: Expression, checker: CheckerAdapter): number | undefined {
  const literal = ts.skipOuterExpressions(spread);
  if (ts.isArrayLiteralExpression(literal) && literal.elements.length === 0) return 0;
  const type = checker.getTypeAtLocation(spread);
  if (!checker.isTupleType?.(type)) return;
  const elements = checker.getTypeArguments(type);
  // A rest element has no indexed property of its own.
  return elements.every((_, index) => type.getProperty(String(index))) ? elements.length : undefined;
}

// The call's arguments with tuple spreads expanded; a tuple element is `unknown`. Undefined when a
// spread of unknown length may expand into any position.
function expandedArguments(call: CallExpression, checker: CheckerAdapter): (Expression | 'unknown')[] | undefined {
  const expanded: (Expression | 'unknown')[] = [];
  for (const argument of call.arguments) {
    if (!ts.isSpreadElement(argument)) {
      expanded.push(argument);
      continue;
    }
    const length = spreadLength(argument.expression, checker);
    if (length === undefined) return;
    expanded.push(...Array.from({ length }, () => 'unknown' as const));
  }
  return expanded;
}

// Anything but an object literal (a variable, a tuple element) may carry the key, since request
// options are often built once and reused. `undefined` and `null` pass no options.
function mayCarry(argument: Expression | 'unknown', key: string, checker: CheckerAdapter): boolean {
  if (argument === 'unknown') return true;
  if (staticNullish(argument, checker)) return false;
  const options = ts.skipOuterExpressions(argument);
  return !ts.isObjectLiteralExpression(options) || isEffectivelySet(options, key, checker) !== false;
}

// Whether an argument from `firstIndex` on may carry `key`.
function argumentsMayCarry(call: CallExpression, firstIndex: number, key: string, checker: CheckerAdapter): boolean {
  const expanded = expandedArguments(call, checker);
  return !expanded || expanded.slice(firstIndex).some((argument) => mayCarry(argument, key, checker));
}

// Stripe reads options from the argument after the params. A transfer reversal's params come after
// the transfer id, so once a third argument is passed the second one holds params, not options.
function stripeOptionsIndex(call: CallExpression, method: string): number {
  return method === 'createReversal' && call.arguments.length > 2 && !call.arguments.some(ts.isSpreadElement) ? 2 : 1;
}

function checkStripe(call: CallExpression, callee: PropertyAccessExpression, context: PerformanceRuleContext): void {
  const resource = ts.skipOuterExpressions(callee.expression);
  if (!ts.isPropertyAccessExpression(resource)) return;
  const method = callee.name.text;
  if (!STRIPE_MONEY_CALLS.get(resource.name.text)?.has(method)) return;
  if (!declaredInPackage(callee, context.checker, STRIPE_PACKAGES)) return;
  if (argumentsMayCarry(call, stripeOptionsIndex(call, method), 'idempotencyKey', context.checker)) return;
  context.report(
    call,
    RULE_ID,
    `\`${resource.name.text}.${method}()\` moves money without an \`idempotencyKey\` option, ${retryRisk} charge, refund or pay out twice. Pass \`{ idempotencyKey }\` derived from a stable order or attempt id.`,
  );
}

function checkAdyen(call: CallExpression, callee: PropertyAccessExpression, context: PerformanceRuleContext): void {
  const method = callee.name.text;
  const optionsIndex = ADYEN_MONEY_CALLS.get(method);
  const argumentCount = expandedArguments(call, context.checker)?.length ?? call.arguments.length;
  if (optionsIndex === undefined || argumentCount < optionsIndex) return;
  if (!declaredInPackage(callee, context.checker, ADYEN_PACKAGES)) return;
  if (argumentsMayCarry(call, optionsIndex, 'idempotencyKey', context.checker)) return;
  context.report(
    call,
    RULE_ID,
    `Adyen \`${method}()\` moves money without an \`idempotencyKey\` request option, ${retryRisk} charge, capture or refund twice. Pass \`{ idempotencyKey }\` as the request options, derived from a stable order or attempt id.`,
  );
}

function checkPayPal(call: CallExpression, callee: PropertyAccessExpression, context: PerformanceRuleContext): void {
  const method = callee.name.text;
  if (!PAYPAL_MONEY_METHODS.has(method) || call.arguments.length === 0) return;
  if (!declaredInPackage(callee, context.checker, PAYPAL_PACKAGES)) return;
  if (argumentsMayCarry(call, 0, 'paypalRequestId', context.checker)) return;
  context.report(
    call,
    RULE_ID,
    `PayPal \`${method}()\` moves money without a \`paypalRequestId\`, ${retryRisk} capture or refund twice. Set \`paypalRequestId\` from a stable order or attempt id.`,
  );
}

function leftmostIdentifier(expression: Expression): Node {
  let current = ts.skipOuterExpressions(expression);
  while (ts.isPropertyAccessExpression(current)) current = ts.skipOuterExpressions(current.expression);
  return current;
}

// `new paypal.payments.CapturesRefundRequest(id)` with `paypal` imported from the legacy SDK.
function legacyMoneyRequestName(initializer: Expression | undefined, checker: CheckerAdapter): string | undefined {
  const created = initializer && ts.skipOuterExpressions(initializer);
  if (!created || !ts.isNewExpression(created)) return;
  const constructor = ts.skipOuterExpressions(created.expression);
  if (!ts.isPropertyAccessExpression(constructor) || !PAYPAL_LEGACY_MONEY_REQUESTS.has(constructor.name.text)) return;
  if (importedFrom(leftmostIdentifier(constructor), checker)?.module !== PAYPAL_LEGACY_MODULE) return;
  return constructor.name.text;
}

// A shorthand property (`configure({ request })`) resolves to the value it reads, not the property.
function declarationOfIdentifier(node: Node, checker: CheckerAdapter): Node | undefined {
  const symbol = ts.isShorthandPropertyAssignment(node.parent)
    ? checker.getShorthandAssignmentValueSymbol(node.parent)
    : checker.getSymbolAtLocation(node);
  return symbol?.declarations?.[0];
}

// `const client = new paypal.core.PayPalHttpClient(env)` with `paypal` imported from the legacy SDK.
function isLegacyClient(receiver: Expression, checker: CheckerAdapter): boolean {
  const client = ts.skipOuterExpressions(receiver);
  if (!ts.isIdentifier(client)) return false;
  const declaration = declarationOfIdentifier(client, checker);
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return false;
  const created = ts.skipOuterExpressions(declaration.initializer);
  if (!ts.isNewExpression(created)) return false;
  const constructor = ts.skipOuterExpressions(created.expression);
  return (
    ts.isPropertyAccessExpression(constructor) &&
    constructor.name.text === 'PayPalHttpClient' &&
    importedFrom(leftmostIdentifier(constructor), checker)?.module === PAYPAL_LEGACY_MODULE
  );
}

// `client.execute` on the SDK client: an `execute` the SDK's types declare or, for the untyped SDK, a
// client built from its `PayPalHttpClient`.
function isSdkExecuteMember(expression: Expression, checker: CheckerAdapter): boolean {
  const callee = ts.skipOuterExpressions(expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'execute') return false;
  return (
    declaredInPackage(callee, checker, PAYPAL_LEGACY_CLIENT_PACKAGES) || isLegacyClient(callee.expression, checker)
  );
}

// `const execute = client.execute.bind(client)`.
function isBoundSdkExecute(callee: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(callee)) return false;
  const sourceText = callee.getSourceFile().text;
  if (!sourceText.includes('bind') && !sourceText.includes('\\u')) return false;
  const declaration = declarationOfIdentifier(callee, checker);
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return false;
  if (!(declaration.parent.flags & ts.NodeFlags.Const)) return false;
  const bound = ts.skipOuterExpressions(declaration.initializer);
  if (!ts.isCallExpression(bound)) return false;
  const argumentsPassed = expandedArguments(bound, checker);
  if (argumentsPassed?.length !== 1 || argumentsPassed[0] === 'unknown') return false;
  const bind = ts.skipOuterExpressions(bound.expression);
  if (!ts.isPropertyAccessExpression(bind) || bind.name.text !== 'bind') return false;
  const member = ts.skipOuterExpressions(bind.expression);
  const thisArgument = ts.skipOuterExpressions(argumentsPassed[0]);
  return (
    ts.isPropertyAccessExpression(member) &&
    thisArgument.getText() === ts.skipOuterExpressions(member.expression).getText() &&
    isSdkExecuteMember(member, checker)
  );
}

// `client.execute(request)` on the SDK client, or through an `execute` bound to it. Any other
// `execute` (a project wrapper, or an interface it implements) may set the header before sending, so
// it leaves the request unproven.
function isSdkExecute(call: CallExpression, checker: CheckerAdapter): boolean {
  if (call.arguments.length !== 1) return false;
  const callee = ts.skipOuterExpressions(call.expression);
  return isSdkExecuteMember(callee, checker) || isBoundSdkExecute(callee, checker);
}

// `request.headers['Content-Type'] = value`: a write to a header other than `PayPal-Request-Id`.
function isOtherHeaderWrite(headers: Node): boolean {
  const header = headers.parent;
  if (!ts.isPropertyAccessExpression(header) && !ts.isElementAccessExpression(header)) return false;
  const name = staticMemberName(header);
  const assignment = header.parent;
  return (
    name !== undefined &&
    name.toLowerCase() !== PAYPAL_REQUEST_ID_HEADER &&
    ts.isBinaryExpression(assignment) &&
    assignment.left === header &&
    assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken
  );
}

function isWrapper(node: Node): boolean {
  return (
    ts.isParenthesizedExpression(node) ||
    ts.isAsExpression(node) ||
    ts.isSatisfiesExpression(node) ||
    ts.isNonNullExpression(node) ||
    ts.isTypeAssertionExpression(node)
  );
}

// A reference that cannot set the request header: the SDK `execute(request)` argument (parenthesized
// or asserted), a setup call, or a write to another header.
function isHarmlessReference(reference: Node, checker: CheckerAdapter): boolean {
  let value = reference;
  while (isWrapper(value.parent)) value = value.parent;
  const parent = value.parent;
  if (ts.isCallExpression(parent)) return parent.arguments[0] === value && isSdkExecute(parent, checker);
  if (!ts.isPropertyAccessExpression(parent) || parent.expression !== value) return false;
  if (parent.name.text === 'headers') return isOtherHeaderWrite(parent);
  return (
    PAYPAL_LEGACY_SETUP_METHODS.has(parent.name.text) &&
    ts.isCallExpression(parent.parent) &&
    parent.parent.expression === parent
  );
}

// A use after `execute` in the same function cannot change the request that call sent, unless a loop
// around the call, and not around the request's declaration, sends it again.
function runsAfter(reference: Node, execute: CallExpression, declaration: VariableDeclaration): boolean {
  if (reference.pos < execute.end) return false;
  const owner = ts.findAncestor(execute, ts.isFunctionLike);
  if (ts.findAncestor(reference, ts.isFunctionLike) !== owner) return false;
  for (let node = execute.parent; node && node !== owner; node = node.parent) {
    const declaredInside = declaration.pos >= node.pos && declaration.end <= node.end;
    if (ts.isIterationStatement(node, false) && !declaredInside) return false;
  }
  return true;
}

// The header is set by mutation (`request.payPalRequestId(id)`, `request.headers[...] = id`) or by a
// helper the request is passed to, so every other use of the request before `execute` leaves the
// call unproven.
function onlyHarmlessReferences(
  declaration: VariableDeclaration,
  execute: CallExpression,
  checker: CheckerAdapter,
): boolean {
  const scope = ts.findAncestor(declaration, (node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  if (!scope || !ts.isIdentifier(declaration.name)) return false;
  const name = declaration.name.text;
  let harmless = true;
  (function visit(node: Node): void {
    if (!harmless) return;
    if (
      ts.isIdentifier(node) &&
      node !== declaration.name &&
      node.text === name &&
      declarationOfIdentifier(node, checker) === declaration
    ) {
      harmless = runsAfter(node, execute, declaration) || isHarmlessReference(node, checker);
    }
    ts.forEachChild(node, visit);
  })(scope);
  return harmless;
}

function checkPayPalLegacy(call: CallExpression, context: PerformanceRuleContext): void {
  if (!isSdkExecute(call, context.checker)) return;
  const request = ts.skipOuterExpressions(call.arguments[0]);
  if (!ts.isIdentifier(request)) return;
  const declaration = declarationOfIdentifier(request, context.checker);
  if (!declaration || !ts.isVariableDeclaration(declaration)) return;
  if (!ts.isVariableDeclarationList(declaration.parent) || !(declaration.parent.flags & ts.NodeFlags.Const)) return;
  const requestName = legacyMoneyRequestName(declaration.initializer, context.checker);
  if (!requestName || !onlyHarmlessReferences(declaration, call, context.checker)) return;
  context.report(
    call,
    RULE_ID,
    `PayPal \`${requestName}\` is executed without a \`PayPal-Request-Id\` header, ${retryRisk} capture or refund twice. Call \`request.payPalRequestId(id)\` with a stable order or attempt id before \`execute()\`.`,
  );
}

function checkPaymentIdempotency(call: CallExpression, context: PerformanceRuleContext): void {
  checkPayPalLegacy(call, context);
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  checkStripe(call, callee, context);
  checkAdyen(call, callee, context);
  checkPayPal(call, callee, context);
}

export { checkPaymentIdempotency };
