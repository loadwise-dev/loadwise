// error-stack-in-response and database-error-in-response through framework response helpers: Hono
// context writers, SvelteKit and Remix/React Router `json`/`data`/`error`, h3 `createError` and
// handler results, and values returned from Next server actions.
import { ts } from '../../performance/engine/compiler.js';
import { isHonoHandler, isServerAction } from '../../performance/request/request-handlers.js';
import { importedFrom } from '../bindings.js';
import { checkBody, checkDatabaseBody, checkStackReads } from './error-responses.js';
import { unwrap, unwrapAwaited, findProperty, isFullyLiteral, methodName, nameText } from './literals.js';
import type { ArrowFunction, CallExpression, Expression, Node, ReturnStatement } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const serverErrorStatusMinimum = 500;
const honoWriters = new Set(['json', 'text', 'html', 'body']);
const honoModule = /^hono(?:\/|$)/;
const svelteKitModule = '@sveltejs/kit';
const remixModule = /^(?:@remix-run\/(?:node|cloudflare|deno|server-runtime)|react-router)$/;
const remixResponders = new Set(['json', 'data']);
const h3Modules = new Set(['h3', 'nitropack', 'nitropack/runtime', '#imports']);
const h3HandlerFactories = new Set(['defineEventHandler', 'eventHandler']);
// Nuxt auto-imports h3 helpers inside `server/`, so they carry no import there.
const nuxtServerFile = /(?:^|[\\/])server[\\/]/;
// h3 serializes `data` only; `cause` stays on the server.
const h3DataProperty = 'data';
const h3ServerOnlyProperty = 'cause';

// A literal 5xx or no status (the 200 default) keeps the database check; a 4xx or a computed status
// is a mapped error.
function isServerErrorOrUnset(status: Expression | undefined): boolean {
  const node = unwrap(status);
  if (!node) return true;
  if (ts.isNumericLiteral(node)) return Number(node.text) >= serverErrorStatusMinimum;
  if (!ts.isObjectLiteralExpression(node)) return false;
  const found = findProperty(node, 'status');
  return found ? isServerErrorOrUnset(found.value) : isFullyLiteral(node);
}

function checkResponse(body: Expression | undefined, status: Expression | undefined, context: SecurityRuleContext) {
  if (!body) return;
  checkBody(body, context);
  if (isServerErrorOrUnset(status)) checkDatabaseBody(body, context);
}

// `app` in `app.onError(...)` is a `new Hono()` from the hono package.
function isHonoApp(receiver: Expression, context: SecurityRuleContext) {
  const node = unwrap(receiver);
  if (!ts.isIdentifier(node)) return false;
  const declaration = context.checker.getSymbolAtLocation(node)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration)) return false;
  const initializer = unwrap(declaration.initializer);
  if (!initializer || !ts.isNewExpression(initializer)) return false;
  const constructor = unwrap(initializer.expression);
  return honoModule.test(importedFrom(constructor, context.checker)?.module ?? '');
}

// `c` in a Hono route handler `(c) => ...`, or in an error handler `app.onError((err, c) => ...)`.
function isHonoContext(receiver: Expression, context: SecurityRuleContext) {
  if (!ts.isIdentifier(receiver)) return false;
  const declaration = context.checker.getSymbolAtLocation(receiver)?.valueDeclaration;
  if (!declaration || !ts.isParameter(declaration)) return false;
  const handler = declaration.parent;
  const position = handler.parameters.indexOf(declaration);
  if (position === 0) return isHonoHandler(handler);
  const registration = handler.parent;
  return (
    position === 1 &&
    ts.isCallExpression(registration) &&
    registration.arguments[0] === handler &&
    methodName(registration) === 'onError' &&
    ts.isPropertyAccessExpression(registration.expression) &&
    isHonoApp(registration.expression.expression, context)
  );
}

// The h3 helper an identifier names: imported from h3/Nitro, or auto-imported in a Nuxt `server/`
// file.
function h3HelperName(callee: Expression, context: SecurityRuleContext) {
  if (!ts.isIdentifier(callee)) return;
  const binding = importedFrom(callee, context.checker);
  if (binding) return h3Modules.has(binding.module) ? binding.exported : undefined;
  const autoImported =
    !context.checker.getSymbolAtLocation(callee) && nuxtServerFile.test(callee.getSourceFile().fileName);
  return autoImported ? callee.text : undefined;
}

// `createError({ statusMessage, data })`: the stack anywhere, and a whole error only in `data`.
function checkCreateError(input: Expression | undefined, context: SecurityRuleContext) {
  const node = unwrap(input);
  if (!node) return;
  if (!ts.isObjectLiteralExpression(node)) {
    if (!ts.isIdentifier(node)) checkStackReads(node, context);
    return;
  }
  for (const property of node.properties) {
    if (!ts.isPropertyAssignment(property)) continue;
    const name = nameText(property.name);
    if (name === h3DataProperty) checkBody(property.initializer, context);
    else if (name !== h3ServerOnlyProperty) checkStackReads(property.initializer, context);
  }
}

function checkImportedHelper(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  const binding = importedFrom(callee, context.checker);
  const [first, second] = call.arguments;
  if (binding?.module === svelteKitModule) {
    if (binding.exported === 'json') checkResponse(first, second, context);
    else if (binding.exported === 'error') checkResponse(second, first, context);
    return;
  }
  if (binding && remixModule.test(binding.module) && remixResponders.has(binding.exported ?? ''))
    return checkResponse(first, second, context);
  if (h3HelperName(callee, context) === 'createError') checkCreateError(first, context);
}

function checkCall(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return checkImportedHelper(call, context);
  if (honoWriters.has(callee.name.text) && isHonoContext(unwrap(callee.expression), context))
    checkResponse(call.arguments[0], call.arguments[1], context);
}

function isH3Handler(handler: Node, context: SecurityRuleContext) {
  const registration = handler.parent;
  if (!ts.isCallExpression(registration) || registration.arguments[0] !== handler) return false;
  const name = h3HelperName(unwrap(registration.expression), context);
  return name !== undefined && h3HandlerFactories.has(name);
}

// A value returned from a server action or an h3 handler is the response body. Returned calls are
// left to the call checks, and h3 turns a returned Error into its own masked error response.
function checkReturnedValue(value: Expression | undefined, handler: Node, context: SecurityRuleContext) {
  const body = unwrapAwaited(value);
  if (!body || ts.isCallExpression(body) || ts.isNewExpression(body)) return;
  if (isServerAction(handler)) return checkResponse(body, undefined, context);
  if (!ts.isIdentifier(body) && isH3Handler(handler, context)) checkResponse(body, undefined, context);
}

function checkReturn(node: ReturnStatement, context: SecurityRuleContext) {
  const handler = ts.findAncestor(node.parent, ts.isFunctionLike);
  if (handler) checkReturnedValue(node.expression, handler, context);
}

function checkArrowBody(node: ArrowFunction, context: SecurityRuleContext) {
  if (!ts.isBlock(node.body)) checkReturnedValue(node.body, node, context);
}

export { checkCall, checkReturn, checkArrowBody };
