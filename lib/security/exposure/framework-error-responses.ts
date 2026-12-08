// error-stack-in-response and database-error-in-response through framework response helpers: Hono
// context writers, SvelteKit and Remix/React Router `json`/`data`/`error`, h3 `createError` and
// handler results, and values returned from Next server actions.
import { ts } from '../../performance/engine/compiler.js';
import { isHonoHandler, isServerAction } from '../../performance/request/request-handlers.js';
import { constInitializer } from '../../shared/analysis/ast-semantics.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { importedFrom } from '../bindings.js';
import { checkBody, checkDatabaseBody, checkStackReads } from './error-responses.js';
import { isHonoErrorHandler } from './hono-apps.js';
import { unwrap, unwrapAwaited, findProperty, isFullyLiteral, nameText } from './literals.js';
import { localResponseContext } from './local-response-payload.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  ReturnStatement,
} from 'typescript';
import type { ModuleBinding, SecurityRuleContext } from '../../shared/types.js';

const serverErrorStatusMinimum = 500;
const honoWriters = new Set(['json', 'text', 'html', 'body']);
const svelteKitModule = '@sveltejs/kit';
const remixModule = /^(?:@remix-run\/(?:node|cloudflare|deno|server-runtime)|react-router)$/;
const remixResponders = new Set(['json', 'data']);
const h3Modules = new Set(['h3', 'nitropack', 'nitropack/runtime', '#imports']);
const h3HandlerFactories = new Set(['defineEventHandler', 'eventHandler']);
// Nuxt auto-imports h3 helpers inside `server/`, so they carry no import there.
const nuxtServerFile = /(?:^|[\\/])server[\\/]/;
// Nuxt writes global declarations for its auto-imports under `.nuxt/`.
const nuxtGeneratedFile = /(?:^|\/)\.nuxt\//;
// h3 serializes `data` only; `cause` stays on the server.
const h3DataProperty = 'data';
const h3ServerOnlyProperty = 'cause';
const h3StatusProperties = ['statusCode', 'status'];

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

// `c` in a Hono route handler `(c) => ...`, or in an error handler `app.onError((err, c) => ...)`.
function isHonoContext(receiver: Expression, context: SecurityRuleContext) {
  if (!ts.isIdentifier(receiver)) return false;
  const declaration = context.checker.getSymbolAtLocation(receiver)?.valueDeclaration;
  if (!declaration || !ts.isParameter(declaration)) return false;
  const handler = declaration.parent;
  const position = handler.parameters.indexOf(declaration);
  if (position === 0) return isHonoHandler(handler);
  return position === 1 && isHonoErrorHandler(handler, context);
}

// The module export a callee names: an imported helper, or a member of a namespace import
// (`kit.json`, `h3.createError`).
function helperBinding(callee: Expression, context: SecurityRuleContext): ModuleBinding | undefined {
  if (!ts.isPropertyAccessExpression(callee)) return importedFrom(callee, context.checker);
  const namespace = importedFrom(unwrap(callee.expression), context.checker);
  return namespace?.exported === '*' ? { module: namespace.module, exported: callee.name.text } : undefined;
}

// A Nuxt auto-import has no declaration, or only the global ones Nuxt generates under `.nuxt/`.
function isNuxtAutoImport(callee: Expression, context: SecurityRuleContext): callee is Identifier {
  if (!ts.isIdentifier(callee) || !nuxtServerFile.test(callee.getSourceFile().fileName)) return false;
  const declarations = context.checker.getSymbolAtLocation(callee)?.declarations ?? [];
  return declarations.every((declaration) =>
    nuxtGeneratedFile.test(normalizeSlashes(declaration.getSourceFile().fileName)),
  );
}

// The h3 helper a callee names: imported from h3/Nitro, or auto-imported in a Nuxt `server/` file.
function h3HelperName(callee: Expression, context: SecurityRuleContext) {
  const binding = helperBinding(callee, context);
  if (binding) return h3Modules.has(binding.module) ? binding.exported : undefined;
  return isNuxtAutoImport(callee, context) ? callee.text : undefined;
}

// A payload built in a local `const` (`const body = { ... }; return body;`) is read from its object
// or array literal.
function localPayload(value: Expression, context: SecurityRuleContext): Expression {
  const node = unwrap(value);
  const initializer = ts.isIdentifier(node) ? constInitializer(node, context.checker) : undefined;
  return initializer && (ts.isObjectLiteralExpression(initializer) || ts.isArrayLiteralExpression(initializer))
    ? initializer
    : node;
}

// h3 answers `createError` with status 500 unless `statusCode` says otherwise.
function createErrorStatus(options: ObjectLiteralExpression): Expression | undefined {
  for (const name of h3StatusProperties) {
    const found = findProperty(options, name);
    if (found) return found.value;
  }
  return isFullyLiteral(options) ? undefined : options;
}

function checkCreateErrorOptions(
  options: ObjectLiteralExpression,
  context: SecurityRuleContext,
  writtenKeys = new Set<string>(),
  visitedOptions = new Set<ObjectLiteralExpression>(),
) {
  if (visitedOptions.has(options)) return;
  visitedOptions.add(options);
  const status = createErrorStatus(options);
  for (const property of options.properties.toReversed()) {
    if (ts.isSpreadAssignment(property)) {
      const spread = localPayload(property.expression, context);
      if (ts.isObjectLiteralExpression(spread)) checkCreateErrorOptions(spread, context, writtenKeys, visitedOptions);
      continue;
    }
    const value = ts.isPropertyAssignment(property)
      ? property.initializer
      : ts.isShorthandPropertyAssignment(property)
        ? property.name
        : undefined;
    if (!value) continue;
    const name = nameText(property.name);
    if (name !== undefined) {
      if (writtenKeys.has(name)) continue;
      writtenKeys.add(name);
    }
    if (name === h3DataProperty) {
      const data = localPayload(value, context);
      checkResponse(data, status, localResponseContext(data, value, context));
    } else if (name !== h3ServerOnlyProperty && ts.isPropertyAssignment(property)) checkStackReads(value, context);
  }
}

// `createError({ statusMessage, data })`: the stack anywhere, and a whole error or, unless the status
// is a literal 4xx, a database error only in `data`.
function checkCreateError(input: Expression | undefined, context: SecurityRuleContext) {
  if (!input) return;
  const node = localPayload(input, context);
  if (ts.isObjectLiteralExpression(node)) return checkCreateErrorOptions(node, context);
  if (!ts.isIdentifier(node)) checkStackReads(node, context);
}

function checkImportedHelper(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  const binding = helperBinding(callee, context);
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
  if (
    ts.isPropertyAccessExpression(callee) &&
    honoWriters.has(callee.name.text) &&
    isHonoContext(unwrap(callee.expression), context)
  )
    return checkResponse(call.arguments[0], call.arguments[1], context);
  checkImportedHelper(call, context);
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
  const returned = unwrapAwaited(value);
  if (!returned || ts.isCallExpression(returned) || ts.isNewExpression(returned)) return;
  const body = localPayload(returned, context);
  if (!isServerAction(handler) && (ts.isIdentifier(body) || !isH3Handler(handler, context))) return;
  checkResponse(body, undefined, localResponseContext(body, returned, context));
}

function checkReturn(node: ReturnStatement, context: SecurityRuleContext) {
  const handler = ts.findAncestor(node.parent, ts.isFunctionLike);
  if (handler) checkReturnedValue(node.expression, handler, context);
}

function checkArrowBody(node: ArrowFunction, context: SecurityRuleContext) {
  if (!ts.isBlock(node.body)) checkReturnedValue(node.body, node, context);
}

export { checkCall, checkReturn, checkArrowBody };
