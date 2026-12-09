import { ts } from '../engine/compiler.js';
import { findRepeatOwner, outerExpression } from '../collections/repeated.js';
import { isSessionIndependentCheckoutQuery } from './pg-integrity.js';
import { importedMember, staticMemberName, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { creationMethods, driverCreation, drivers, pgDriver } from './pool-drivers.js';
import type { DriverSpec } from './pool-drivers.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionExpression,
  Identifier,
  NewExpression,
  Node,
  PropertyAccessExpression,
  SourceFile,
  SyntaxKind,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { RepeatOwner } from '../types/repeat-owner.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

const httpModules = new Set(['http', 'https', 'node:http', 'node:https']);
const routeMethods = new Set(['get', 'post', 'put', 'patch', 'delete', 'head', 'options', 'all']);
const driverFiles = new WeakMap<SourceFile, boolean>();
const cachingOperators = (): readonly SyntaxKind[] => [
  ts.SyntaxKind.QuestionQuestionEqualsToken,
  ts.SyntaxKind.BarBarEqualsToken,
  ts.SyntaxKind.QuestionQuestionToken,
  ts.SyntaxKind.BarBarToken,
];

function containsDriverLiteral(node: Node): true | undefined {
  if (ts.isStringLiteralLike(node) && drivers.has(node.text)) return true;
  return ts.forEachChild(node, containsDriverLiteral);
}

// Escapes can hide a driver from the raw text search, so also check cooked literals in those files.
function mayLoadDriver(file: SourceFile): boolean {
  let mayLoad = driverFiles.get(file);
  if (mayLoad === undefined) {
    mayLoad =
      [...drivers.keys()].some((name) => ["'", '"', '`'].some((quote) => file.text.includes(quote + name + quote))) ||
      (file.text.includes('\\') && containsDriverLiteral(file) === true);
    driverFiles.set(file, mayLoad);
  }
  return mayLoad;
}

function requestHandlerOwner(
  node: Node,
  context: PerformanceRuleContext,
): ArrowFunction | FunctionExpression | undefined {
  for (let current = node.parent; current; current = current.parent) {
    if (ts.isPropertyDeclaration(current)) return;
    if (!ts.isFunctionLike(current)) continue;
    if (!ts.isArrowFunction(current) && !ts.isFunctionExpression(current)) return;
    if (ts.isFunctionExpression(current) && current.asteriskToken) return;
    const handler = outerExpression(current);
    const registration = handler.parent;
    if (!ts.isCallExpression(registration) || registration.arguments.at(-1) !== handler) return;
    const callee = unwrapExpression(registration.expression);
    const imported = importedMember(callee, context.checker);
    if (imported?.exported === 'createServer' && httpModules.has(imported.module) && registration.arguments.length <= 2)
      return current;
    if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return;
    const method = staticMemberName(callee);
    if (method === undefined || !routeMethods.has(method) || registration.arguments.length < 2) return;
    const router = callee.expression;
    if (
      context.isPackageType(
        router,
        ['@types/express', '@types/express-serve-static-core', 'express-serve-static-core'],
        ['Express', 'Application', 'Router', 'IRouter'],
      ) ||
      context.isPackageType(router, ['fastify'], ['FastifyInstance'])
    )
      return current;
    return;
  }
}

function guardsSharedBinding(
  guard: Expression,
  destination: Expression,
  owner: RepeatOwner,
  checker: CheckerAdapter,
): boolean {
  if (
    !ts.isIdentifier(destination) ||
    !ts.isBinaryExpression(guard) ||
    (guard.operatorToken.kind !== ts.SyntaxKind.EqualsEqualsToken &&
      guard.operatorToken.kind !== ts.SyntaxKind.EqualsEqualsEqualsToken)
  )
    return false;
  const left = unwrapExpression(guard.left);
  const right = unwrapExpression(guard.right);
  const leftIsRead = ts.isIdentifier(left) && left.text === destination.text;
  const read = leftIsRead ? left : right;
  const sentinel = leftIsRead ? right : left;
  if (!ts.isIdentifier(read) || read.text !== destination.text) return false;
  if (
    sentinel.kind !== ts.SyntaxKind.NullKeyword &&
    !(
      ts.isIdentifier(sentinel) &&
      sentinel.text === 'undefined' &&
      checker.getTypeAtLocation(sentinel).flags & ts.TypeFlags.Undefined
    )
  )
    return false;
  const symbol = checker.getSymbolAtLocation(destination);
  const declaration = symbol?.valueDeclaration;
  return (
    !!declaration &&
    symbol === checker.getSymbolAtLocation(read) &&
    (declaration.getSourceFile() !== owner.getSourceFile() ||
      declaration.pos < owner.pos ||
      declaration.end > owner.end)
  );
}

function isOutsideOwner(node: Node, owner: RepeatOwner): boolean {
  return node.getSourceFile() !== owner.getSourceFile() || node.pos < owner.pos || node.end > owner.end;
}

function isPersistentTarget(target: Expression, owner: RepeatOwner, checker: CheckerAdapter): boolean {
  if (ts.isIdentifier(target)) {
    const declaration = checker.getSymbolAtLocation(target)?.valueDeclaration;
    return Boolean(declaration && isOutsideOwner(declaration, owner));
  }
  let root: Expression = target;
  while (ts.isPropertyAccessExpression(root) || ts.isElementAccessExpression(root)) {
    root = unwrapExpression(root.expression);
  }
  if (root.kind === ts.SyntaxKind.ThisKeyword) {
    const thisOwner = thisBindingOwner(target);
    return Boolean(thisOwner && isOutsideOwner(thisOwner, owner));
  }
  if (ts.isIdentifier(root)) {
    const declaration = aliasedDeclaration(root, checker);
    return Boolean(declaration && isOutsideOwner(declaration, owner));
  }
  return false;
}

// An object literal only binds `this` for its methods and accessors, not for property initializers.
function thisBindingOwner(target: Node): Node | undefined {
  for (let child: Node = target, current = target.parent; current; child = current, current = current.parent) {
    if (ts.isClassLike(current)) return current;
    if (ts.isObjectLiteralExpression(current) && ts.isFunctionLike(child) && !ts.isArrowFunction(child)) return current;
  }
}

// Follows `const alias = other` chains so a loop-local alias of shared storage is still shared.
function aliasedDeclaration(identifier: Identifier, checker: CheckerAdapter): Node | undefined {
  let current = identifier;
  for (let depth = 0; depth < 8; depth++) {
    const declaration = resolvedSymbol(current, checker)?.valueDeclaration;
    if (
      !declaration ||
      !ts.isVariableDeclaration(declaration) ||
      !(declaration.parent.flags & ts.NodeFlags.Const) ||
      !declaration.initializer
    )
      return declaration;
    const initializer = unwrapExpression(declaration.initializer);
    if (!ts.isIdentifier(initializer)) return declaration;
    current = initializer;
  }
  return resolvedSymbol(current, checker)?.valueDeclaration;
}

// An imported binding has no value declaration of its own; follow it to the exporting module.
function resolvedSymbol(identifier: Identifier, checker: CheckerAdapter) {
  const symbol = checker.getSymbolAtLocation(identifier);
  return symbol && symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol;
}

function cachedInitialization(node: Node, owner: RepeatOwner, checker: CheckerAdapter) {
  let destination: Expression | undefined;
  for (
    let child: Node = node, parent: Node | undefined = node.parent;
    parent && parent !== owner;
    child = parent, parent = parent.parent
  ) {
    if (ts.isBinaryExpression(parent) && parent.right === child) {
      const operator = parent.operatorToken.kind;
      if (cachingOperators().includes(operator) && isPersistentTarget(unwrapExpression(parent.left), owner, checker))
        return true;
      if (operator === ts.SyntaxKind.EqualsToken) destination = unwrapExpression(parent.left);
    }
    if (destination && ts.isIfStatement(parent) && child === parent.thenStatement) {
      const guard = unwrapExpression(parent.expression);
      if (
        ts.isPrefixUnaryExpression(guard) &&
        guard.operator === ts.SyntaxKind.ExclamationToken &&
        unwrapExpression(guard.operand).getText() === destination.getText() &&
        isPersistentTarget(destination, owner, checker)
      )
        return true;
      if (guardsSharedBinding(guard, destination, owner, checker)) return true;
    }
  }
  return false;
}

function verifiedDriver(target: Expression, driver: DriverSpec, checker: CheckerAdapter) {
  const declarations = checker.getTypeAtLocation(target).getSymbol()?.declarations;
  return declarations?.some((declaration) => {
    const path = normalizeSlashes(declaration.getSourceFile().fileName);
    const marker = '/node_modules/';
    const start = path.lastIndexOf(marker);
    if (start < 0) return false;
    const withinModules = path.slice(start + marker.length);
    return driver.declarations.some((name) => withinModules.startsWith(name + '/'));
  });
}

function checkLostCheckout(query: CallExpression, callee: PropertyAccessExpression, context: PerformanceRuleContext) {
  if (!query.arguments.length || ts.isOptionalChain(query)) return;
  const client = unwrapExpression(callee.expression);
  if (!ts.isAwaitExpression(client)) return;
  const connect = unwrapExpression(client.expression);
  if (
    !ts.isCallExpression(connect) ||
    connect.arguments.length ||
    !ts.isPropertyAccessExpression(connect.expression) ||
    connect.expression.name.text !== 'connect' ||
    ts.isOptionalChain(connect)
  )
    return;
  const pg = pgDriver.declarations;
  if (
    !context.isPackageType(connect.expression.expression, pg, ['Pool']) ||
    !context.isPackageType(client, pg, ['PoolClient'])
  )
    return;
  const advice = isSessionIndependentCheckoutQuery(query)
    ? 'Call `pool.query()` so the pool manages the checkout.'
    : 'Keep the checked-out client for the operation and any session cleanup. Release it in finally after cleanup, or discard it if cleanup fails.';
  context.report(
    connect,
    'pg-unreleased-checkout',
    'This checkout discards the client after query(), so it cannot be released and leaks a pooled connection. ' +
      advice,
  );
}

function checkPoolCreation(node: CallExpression | NewExpression, context: PerformanceRuleContext) {
  const target = node.expression;
  if (!ts.isNewExpression(node) && ts.isPropertyAccessExpression(target)) {
    if (target.name.text === 'query') checkLostCheckout(node, target, context);
    if (!creationMethods.has(target.name.text)) return;
  }
  if (!mayLoadDriver(node.getSourceFile())) return;
  const created = driverCreation(node, context.checker);
  if (!created) return;
  const owner = findRepeatOwner(node, context.checker) || requestHandlerOwner(node, context);
  if (
    !owner ||
    cachedInitialization(node, owner, context.checker) ||
    !verifiedDriver(unwrapExpression(created.creator), created.driver, context.checker)
  )
    return;
  context.report(
    node,
    'pool-created-per-request-or-item',
    `${created.module}.${created.name} creates a new client or pool on a repeated path, paying connection setup each time and risking connection exhaustion. Create it once at module scope and reuse it; close it at shutdown.`,
  );
}

export { checkPoolCreation };
