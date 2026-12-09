// error-stack-in-response and database-error-in-response through framework response helpers: Hono
// context writers, SvelteKit and Remix/React Router `json`/`data`/`error`, h3 `createError` and
// handler results, and values returned from Next server actions.
import { ts } from '../../performance/engine/compiler.js';
import { isHonoHandler, isServerAction } from '../../performance/request/request-handlers.js';
import {
  constInitializer,
  directGetterValue,
  staticMemberName,
  staticPropertyName,
} from '../../shared/analysis/ast-semantics.js';
import { stableConstValue } from '../../shared/analysis/stable-const-value.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { importedFrom } from '../bindings.js';
import { checkBody, checkDatabaseBody, checkStackReads, underNonProductionGuard } from './error-responses.js';
import { checkCreateError } from './h3-create-error.js';
import { isHonoErrorHandler } from './hono-apps.js';
import { unwrap, unwrapAwaited, findProperty, isFullyLiteral } from './literals.js';
import { isSuppressedPayloadNode, localResponseContext } from './local-response-payload.js';
import type {
  ArrowFunction,
  CallExpression,
  ElementAccessExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  ReturnStatement,
  ShorthandPropertyAssignment,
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
const maxPayloadDepth = 6;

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
  const checkDatabase = isServerErrorOrUnset(status);
  checkBody(body, context);
  if (checkDatabase) checkDatabaseBody(body, context);
  checkScalarInitializers(body, checkDatabase, context);
}

function checkResolvedScalar(
  node: ShorthandPropertyAssignment | Identifier,
  origin: Node,
  checkDatabase: boolean,
  seen: Set<Expression>,
  context: SecurityRuleContext,
) {
  if (isSuppressedPayloadNode(origin, context)) return;
  const id = ts.isShorthandPropertyAssignment(node) ? node.name : node;
  const resolved = localConst(id, context);
  if (resolved === id || seen.has(resolved)) return;
  seen.add(resolved);
  if (!underNonProductionGuard(node)) {
    checkStackReads(resolved, context);
    if (checkDatabase) checkDatabaseBody(resolved, context);
  }
  return resolved;
}

function isInsideAssignmentTarget(node: Node): boolean {
  let current = node;
  while (current.parent) {
    const parent = current.parent;
    if (
      ts.isParenthesizedExpression(parent) ||
      ts.isArrayLiteralExpression(parent) ||
      ts.isObjectLiteralExpression(parent) ||
      ts.isSpreadAssignment(parent) ||
      ts.isSpreadElement(parent) ||
      (ts.isPropertyAssignment(parent) && parent.initializer === current)
    ) {
      current = parent;
      continue;
    }
    if (
      ts.isBinaryExpression(parent) &&
      parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment &&
      parent.left === current
    )
      return true;
    return (ts.isForInStatement(parent) || ts.isForOfStatement(parent)) && parent.initializer === current;
  }
  return false;
}

function isMemberRead(reference: Identifier): boolean {
  let node: Node = reference;
  if (
    (!ts.isPropertyAccessExpression(node.parent) && !ts.isElementAccessExpression(node.parent)) ||
    node.parent.expression !== node
  )
    return false;
  while (
    (ts.isPropertyAccessExpression(node.parent) || ts.isElementAccessExpression(node.parent)) &&
    node.parent.expression === node
  ) {
    node = node.parent;
    while (ts.isParenthesizedExpression(node.parent)) node = node.parent;
  }
  const outer = node.parent;
  if (ts.isDeleteExpression(outer)) return false;
  if (ts.isPrefixUnaryExpression(outer) || ts.isPostfixUnaryExpression(outer)) {
    return outer.operator !== ts.SyntaxKind.PlusPlusToken && outer.operator !== ts.SyntaxKind.MinusMinusToken;
  }
  if (ts.isCallExpression(outer) && outer.expression === node) return false;
  if (ts.isTaggedTemplateExpression(outer) && outer.tag === node) return false;
  if ((ts.isForInStatement(outer) || ts.isForOfStatement(outer)) && outer.initializer === node) return false;
  if (
    ts.isBinaryExpression(outer) &&
    outer.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    outer.operatorToken.kind <= ts.SyntaxKind.LastAssignment &&
    outer.left === node
  )
    return false;
  return !isInsideAssignmentTarget(node);
}

type PropertyLookupResult = { kind: 'found'; value: Expression } | { kind: 'absent' } | { kind: 'unknown' };

function lookupEffectiveProperty(
  receiver: ObjectLiteralExpression,
  key: string,
  context: SecurityRuleContext,
  depth: number,
  visited: Set<ObjectLiteralExpression>,
): PropertyLookupResult {
  if (visited.has(receiver)) return { kind: 'unknown' };
  visited.add(receiver);
  try {
    for (const property of receiver.properties.toReversed()) {
      if (ts.isSpreadAssignment(property)) {
        if (depth >= maxPayloadDepth) return { kind: 'unknown' };
        const spread = resolveScalarObject(property.expression, context, depth + 1);
        if (!spread || !ts.isObjectLiteralExpression(spread)) return { kind: 'unknown' };
        const nested = lookupEffectiveProperty(spread, key, context, depth + 1, visited);
        if (nested.kind !== 'absent') return nested;
        continue;
      }
      const name = staticPropertyName(property.name, context.checker);
      if (name === undefined) {
        if (property.name && ts.isComputedPropertyName(property.name)) return { kind: 'unknown' };
        continue;
      }
      if (name !== key) continue;
      if (ts.isPropertyAssignment(property)) return { kind: 'found', value: unwrap(property.initializer) };
      if (ts.isShorthandPropertyAssignment(property)) return { kind: 'found', value: property.name };
      if (ts.isGetAccessorDeclaration(property)) {
        const getterValue = directGetterValue(property);
        return getterValue ? { kind: 'found', value: unwrap(getterValue) } : { kind: 'unknown' };
      }
      return { kind: 'unknown' };
    }
    return { kind: 'absent' };
  } finally {
    visited.delete(receiver);
  }
}

function resolveScalarObject(expression: Expression, context: SecurityRuleContext, depth = 0): Expression | undefined {
  if (depth >= maxPayloadDepth) return;
  const resolved = stableConstValue(expression, context.checker, isMemberRead);
  if (!resolved) return;
  if (ts.isPropertyAccessExpression(resolved) || ts.isElementAccessExpression(resolved)) {
    const member = resolveScalarMember(resolved, context, depth + 1);
    return member ? stableConstValue(member, context.checker, isMemberRead) : undefined;
  }
  return resolved;
}

function resolveScalarMember(
  node: PropertyAccessExpression | ElementAccessExpression,
  context: SecurityRuleContext,
  depth = 0,
): Expression | undefined {
  const key = staticMemberName(node);
  if (key === undefined) return;
  const receiver = resolveScalarObject(node.expression, context, depth);
  if (!receiver || !ts.isObjectLiteralExpression(receiver)) return;
  const result = lookupEffectiveProperty(receiver, key, context, depth, new Set());
  return result.kind === 'found' ? result.value : undefined;
}

function visitScalarNode(
  node: Node,
  checkDatabase: boolean,
  seen: Set<Expression>,
  context: SecurityRuleContext,
  origin?: Node,
): void {
  if (ts.isFunctionLike(node)) return;
  if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) {
    const scalarOrigin = origin ?? node;
    if (isSuppressedPayloadNode(scalarOrigin, context)) return;
    const selected = resolveScalarMember(node, context);
    if (!selected || seen.has(selected)) return;
    seen.add(selected);
    if (!underNonProductionGuard(node)) {
      checkStackReads(selected, context);
      if (checkDatabase) checkDatabaseBody(selected, context);
    }
    visitScalarNode(selected, checkDatabase, seen, context, scalarOrigin);
    return;
  }
  if (ts.isPropertyAssignment(node)) {
    visitScalarNode(node.initializer, checkDatabase, seen, context, origin);
    return;
  }
  if (ts.isShorthandPropertyAssignment(node) || ts.isIdentifier(node)) {
    const scalarOrigin = origin ?? node;
    const resolved = checkResolvedScalar(node, scalarOrigin, checkDatabase, seen, context);
    if (resolved) visitScalarNode(resolved, checkDatabase, seen, context, scalarOrigin);
    return;
  }
  ts.forEachChild(node, (child) => {
    visitScalarNode(child, checkDatabase, seen, context, origin);
  });
}

function checkScalarInitializers(body: Expression, checkDatabase: boolean, context: SecurityRuleContext) {
  if (underNonProductionGuard(body)) return;
  visitScalarNode(body, checkDatabase, new Set<Expression>([body]), context);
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

// Follow the bounded local aliases of an object or array passed to a response helper.
function localConst(value: Expression, context: SecurityRuleContext): Expression {
  let node = unwrap(value);
  for (let depth = 0; depth < maxPayloadDepth && ts.isIdentifier(node); depth++) {
    const initializer = constInitializer(node, context.checker);
    if (!initializer) break;
    node = initializer;
  }
  return node;
}

function localPayload(value: Expression, context: SecurityRuleContext): Expression {
  const node = localConst(value, context);
  return ts.isObjectLiteralExpression(node) || ts.isArrayLiteralExpression(node) ? node : unwrap(value);
}

const createErrorHelpers = {
  isServerErrorOrUnset,
  localConst,
  localPayload,
  checkScalarInitializers,
};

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
  if (h3HelperName(callee, context) === 'createError') checkCreateError(call, first, context, createErrorHelpers);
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
  if (underNonProductionGuard(returned)) return;
  const resolved = localConst(returned, context);
  const body = ts.isObjectLiteralExpression(resolved) || ts.isArrayLiteralExpression(resolved) ? resolved : returned;
  if (
    !isServerAction(handler) &&
    (!isH3Handler(handler, context) ||
      ts.isIdentifier(resolved) ||
      ts.isCallExpression(resolved) ||
      ts.isNewExpression(resolved))
  )
    return;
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
