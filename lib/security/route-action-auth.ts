// server-action-missing-auth for file-routed form actions: Remix / React Router `action` exports and
// SvelteKit `actions` objects that update or delete data without any sign of an auth check.
import path from 'node:path';
import { ts } from '../performance/engine/compiler.js';
import {
  resolveImportedBinding,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { actionFunction, resolveRouteValue } from './route-action-values.js';
import { identifierReceiver } from '../performance/query-loops/library-transactions.js';
import type {
  CallExpression,
  ExportDeclaration,
  Expression,
  FunctionDeclaration,
  Node,
  SourceFile,
  VariableDeclaration,
  VariableStatement,
} from 'typescript';
import type { CheckerAdapter, ProgramAdapter, SecurityRuleContext } from '../shared/types.js';

import type { ActionFunction } from './route-action-values.js';

const RULE_ID = 'server-action-missing-auth';
const REMIX_MODULE = /^(?:@remix-run\/.+|react-router|@react-router\/.+)$/;
const REMIX_ROUTE_PATH = /(?:^|[/\\])app[/\\]routes[/\\]/;
const SVELTEKIT_PAGE_SERVER = /^\+page\.server\.[cm]?[jt]s$/;
const SVELTEKIT_HOOKS = /^hooks\.server\.[cm]?[jt]s$/;
// Route name words for routes that are public by design, or authenticate by a signature or token
// instead of a session.
const PUBLIC_ROUTE_WORDS = new Set([
  'webhook',
  'webhooks',
  'unsubscribe',
  'reset',
  'verify',
  'confirm',
  'callback',
  'login',
  'signin',
  'signup',
  'register',
  'join',
  'forgot',
  'invite',
  'oauth',
  'auth',
]);
// `sign-in`, `sign_up` and the like; a bare `sign` segment (document signing) is not public.
const SPLIT_SIGN_IN_UP = /sign[-_.](?:in|up)(?![a-z0-9])/i;
// A call or receiver with one of these names is taken as an auth, session or signature check.
const AUTH_NAME = /auth|session|user|login|permission|guard|protect|verify|signature|constructEvent|^require|^ensure/i;
const LOCALS_AUTH_NAME = /user|session|auth/i;
// Middleware exported by a React Router route runs before its action.
const ROUTE_MIDDLEWARE_EXPORTS = new Set(['middleware', 'unstable_middleware']);
// Unambiguous ORM and driver write methods (Mongoose, MongoDB, Prisma bulk, Kysely).
const NAMED_WRITE_METHODS = new Set([
  'updateMany',
  'deleteMany',
  'updateOne',
  'deleteOne',
  'replaceOne',
  'findByIdAndUpdate',
  'findByIdAndDelete',
  'findOneAndUpdate',
  'findOneAndDelete',
  'findOneAndReplace',
  'updateTable',
  'deleteFrom',
]);
// Writes that need a `where` object to tell them apart from `Map#delete` and the like (Prisma, Sequelize).
const WHERE_WRITE_METHODS = new Set(['update', 'delete', 'upsert', 'destroy']);
// `db.update(table).set(...)` (Drizzle) and `knex('t').where(...).del()`.
const CHAINED_WRITE_METHODS = new Set(['update', 'delete', 'del']);
const DRIZZLE_CHAIN_NEXT = new Set(['set', 'where', 'returning']);
const KNEX_FILTERS = new Set(['where', 'whereIn', 'andWhere']);
const MESSAGE =
  'Route action updates or deletes data without an authentication or session check. A parent loader does not protect an action: check the session (for example `requireUser(request)` or `locals.user`) in the action itself.';
const MIDDLEWARE_REASON =
  'The route exports middleware that may authenticate requests before the action runs; check that it covers the write.';
const MAX_HELPER_DEPTH = 16;
const MAX_HELPER_VISITS = 64;
const HOOKS_REASON =
  'A SvelteKit `hooks.server` file may reject unauthenticated requests before this action runs; check that it covers this route.';

const hooksAuthByProgram = new WeakMap<ProgramAdapter, boolean>();

function callName(call: CallExpression): string | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee)) return callee.text;
  return ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee)
    ? staticMemberName(callee)
    : undefined;
}

function hasWhereObject(call: CallExpression): boolean {
  return call.arguments.some((argument) => {
    const value = ts.skipOuterExpressions(argument);
    return (
      ts.isObjectLiteralExpression(value) &&
      value.properties.some((property) => staticPropertyName(property.name) === 'where')
    );
  });
}

function isKnexDelete(receiver: CallExpression, checker: CheckerAdapter): boolean {
  const builder = unwrapExpression(receiver.expression);
  if (resolveImportedBinding(builder, checker)?.module === 'knex') return true;
  const initializer = resolveRouteValue(builder, checker, false);
  return (
    ts.isCallExpression(initializer) &&
    resolveImportedBinding(unwrapExpression(initializer.expression), checker)?.module === 'knex'
  );
}

function isChainedWrite(call: CallExpression, method: string, checker: CheckerAdapter): boolean {
  if (!CHAINED_WRITE_METHODS.has(method)) return false;
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (ts.isCallExpression(receiver)) {
    if (KNEX_FILTERS.has(callName(receiver) ?? '')) return true;
    if (method === 'del' && isKnexDelete(receiver, checker)) return true;
  }
  const next = call.parent;
  return (
    method !== 'del' &&
    call.arguments.length === 1 &&
    (ts.isPropertyAccessExpression(next) || ts.isElementAccessExpression(next)) &&
    next.expression === call &&
    DRIZZLE_CHAIN_NEXT.has(staticMemberName(next) ?? '')
  );
}

function isDataWrite(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  const method = staticMemberName(callee);
  if (!method) return false;
  if (NAMED_WRITE_METHODS.has(method)) return true;
  if (WHERE_WRITE_METHODS.has(method) && hasWhereObject(call)) return true;
  return isChainedWrite(call, method, checker);
}

function chainMentionsLocals(expression: Expression): boolean {
  let current: Expression = ts.skipOuterExpressions(expression);
  while (ts.isPropertyAccessExpression(current) || ts.isCallExpression(current)) {
    if (ts.isPropertyAccessExpression(current) && current.name.text === 'locals') return true;
    current = ts.skipOuterExpressions(current.expression);
  }
  return ts.isIdentifier(current) && current.text === 'locals';
}

// The pattern destructures `locals`: `{ locals: { user } }` in parameters, or `const { user } = locals`
// / `= event.locals`.
function destructuresLocals(holder: Node): boolean {
  if (ts.isBindingElement(holder)) return (holder.propertyName ?? holder.name).getText() === 'locals';
  return (
    ts.isVariableDeclaration(holder) && holder.initializer !== undefined && chainMentionsLocals(holder.initializer)
  );
}

// `locals.user`, `locals['user']`, `event.locals.session`, `locals.pb.authStore`, or a destructured
// `user` from `locals`.
function isLocalsAuthRead(node: Node): boolean {
  const parent = node.parent;
  if (
    parent &&
    ts.isBinaryExpression(parent) &&
    parent.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    parent.left === node
  )
    return false;
  if (ts.isPropertyAccessExpression(node)) {
    return LOCALS_AUTH_NAME.test(node.name.text) && chainMentionsLocals(node.expression);
  }
  if (ts.isElementAccessExpression(node)) {
    const key = node.argumentExpression;
    return ts.isStringLiteralLike(key) && LOCALS_AUTH_NAME.test(key.text) && chainMentionsLocals(node.expression);
  }
  if (!ts.isBindingElement(node) || !ts.isObjectBindingPattern(node.parent)) return false;
  const ownName = node.propertyName ?? node.name;
  return (
    destructuresLocals(node.parent.parent) &&
    !ts.isObjectBindingPattern(ownName) &&
    !ts.isArrayBindingPattern(ownName) &&
    LOCALS_AUTH_NAME.test(ownName.getText())
  );
}

function isAuthCall(call: CallExpression): boolean {
  const name = callName(call);
  if (name === 'require') return false;
  const receiver = identifierReceiver(call);
  return Boolean((name && AUTH_NAME.test(name)) || (receiver && AUTH_NAME.test(receiver)));
}

function isAwaited(call: CallExpression): boolean {
  let outer: Node = call;
  while (outer.parent && unwrapExpression(outer.parent) === call) outer = outer.parent;
  return Boolean(outer.parent && ts.isAwaitExpression(outer.parent));
}

function shortCircuits(operator: number): boolean {
  return (
    operator === ts.SyntaxKind.AmpersandAmpersandToken ||
    operator === ts.SyntaxKind.BarBarToken ||
    operator === ts.SyntaxKind.QuestionQuestionToken
  );
}

// Walk the executed expressions in order. Auth found solely on an optional path must not
// carry forward to unrelated writes. A resolved helper is visited where it is called.
function hasUnguardedWrite(action: ActionFunction, checker: CheckerAdapter): boolean {
  let authSeen = false;
  let unguarded = false;
  let returnedWithoutAuth = false;
  const active = new Set<ActionFunction>();
  let helperVisits = 0;

  function inspectFunction(handler: ActionFunction, propagate: boolean): void {
    if (active.has(handler) || active.size >= MAX_HELPER_DEPTH || helperVisits >= MAX_HELPER_VISITS) return;
    helperVisits++;
    const before = authSeen;
    const previousReturn = returnedWithoutAuth;
    returnedWithoutAuth = false;
    active.add(handler);
    handler.parameters.forEach(visit);
    if (handler.body) visit(handler.body);
    active.delete(handler);
    authSeen = propagate && !returnedWithoutAuth ? authSeen : before;
    returnedWithoutAuth = previousReturn;
  }

  function visitCall(call: CallExpression): void {
    visit(call.expression);
    call.arguments.forEach(visit);
    if (isDataWrite(call, checker)) {
      unguarded ||= !authSeen;
      return;
    }
    const helper = resolveRouteValue(call.expression, checker, false);
    if (actionFunction(helper)) {
      if ('asteriskToken' in helper && helper.asteriskToken) return;
      const isAsync = Boolean(
        ts.getModifiers(helper)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword),
      );
      inspectFunction(helper, !isAsync || isAwaited(call));
    } else {
      authSeen ||= isAuthCall(call);
    }
  }

  function visitBranch(node: Node | undefined): { exits: boolean; checked: boolean } {
    const before = authSeen;
    const exits = node ? visit(node) : false;
    const checked = authSeen;
    authSeen = before;
    return { exits, checked };
  }

  function visitLoop(node: Node): boolean {
    if (ts.isForStatement(node)) {
      if (node.initializer) visit(node.initializer);
      if (node.condition) visit(node.condition);
      visitBranch(node.statement);
      visitBranch(node.incrementor);
      return true;
    }
    if (ts.isWhileStatement(node)) {
      visit(node.expression);
      visitBranch(node.statement);
      return true;
    }
    if (ts.isForInStatement(node) || ts.isForOfStatement(node)) {
      visit(node.expression);
      visitBranch(node.initializer);
      visitBranch(node.statement);
      return true;
    }
    if (ts.isDoStatement(node)) {
      visitBranch(node.statement);
      visitBranch(node.expression);
      return true;
    }
    return false;
  }

  function visitBranches(node: Node): boolean | undefined {
    if (ts.isIfStatement(node)) {
      visit(node.expression);
      const yes = visitBranch(node.thenStatement);
      const no = visitBranch(node.elseStatement);
      authSeen = (yes.exits || yes.checked) && (no.exits || no.checked);
      return yes.exits && no.exits;
    }
    if (ts.isConditionalExpression(node)) {
      visit(node.condition);
      const yes = visitBranch(node.whenTrue);
      const no = visitBranch(node.whenFalse);
      authSeen = yes.checked && no.checked;
      return false;
    }
    if (ts.isBinaryExpression(node) && shortCircuits(node.operatorToken.kind)) {
      visit(node.left);
      visitBranch(node.right);
      return false;
    }
    if (visitLoop(node)) return false;
    if (ts.isCaseBlock(node)) {
      ts.forEachChild(node, (child) => {
        visitBranch(child);
      });
      return false;
    }
    if (ts.isTryStatement(node)) {
      visitBranch(node.tryBlock);
      visitBranch(node.catchClause);
      if (node.finallyBlock) visit(node.finallyBlock);
      return false;
    }
  }

  function visit(node: Node): boolean {
    if (unguarded || ts.isFunctionLike(node)) return false;
    if (isLocalsAuthRead(node)) authSeen = true;
    if (ts.isCallExpression(node)) {
      visitCall(node);
      return false;
    }
    if (ts.isBlock(node) || ts.isCaseClause(node) || ts.isDefaultClause(node)) {
      if (ts.isCaseClause(node)) visit(node.expression);
      return node.statements.some(visit);
    }
    if (ts.isReturnStatement(node) || ts.isThrowStatement(node)) {
      if (node.expression) visit(node.expression);
      if (ts.isReturnStatement(node) && !authSeen) returnedWithoutAuth = true;
      return true;
    }
    const branchesExit = visitBranches(node);
    if (branchesExit !== undefined) return branchesExit;
    ts.forEachChild(node, (child) => {
      visit(child);
    });
    return false;
  }

  inspectFunction(action, true);
  return unguarded;
}

function isExported(declaration: FunctionDeclaration | VariableDeclaration): boolean {
  return (ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export) !== 0;
}

// Exported values by name. An export specifier stays anchored at the route, even when the
// checker resolves it to an implementation in a different project file.
function recordVariableExports(statement: VariableStatement, exports: Map<string, Node>): void {
  for (const declaration of statement.declarationList.declarations) {
    if (ts.isIdentifier(declaration.name) && declaration.initializer && isExported(declaration))
      exports.set(declaration.name.text, unwrapExpression(declaration.initializer));
  }
}

function recordNamedExports(statement: ExportDeclaration, exports: Map<string, Node>): void {
  const clause = statement.exportClause;
  if (statement.isTypeOnly || !clause || !ts.isNamedExports(clause)) return;
  for (const element of clause.elements) {
    if (!element.isTypeOnly) exports.set(element.name.text, element.name);
  }
}

function routeExports(sourceFile: SourceFile): Map<string, Node> {
  const exports = new Map<string, Node>();
  for (const statement of sourceFile.statements) {
    if (ts.isFunctionDeclaration(statement) && statement.name && isExported(statement)) {
      exports.set(statement.name.text, statement);
    } else if (ts.isVariableStatement(statement)) {
      recordVariableExports(statement, exports);
    } else if (ts.isExportDeclaration(statement)) {
      recordNamedExports(statement, exports);
    }
  }
  return exports;
}

function importsModule(sourceFile: SourceFile, pattern: RegExp): boolean {
  return sourceFile.statements.some(
    (statement) =>
      ts.isImportDeclaration(statement) &&
      ts.isStringLiteral(statement.moduleSpecifier) &&
      pattern.test(statement.moduleSpecifier.text),
  );
}

// Ignore public-looking parent directories and flat Remix route parents. Retain the conventional
// two-part webhook basename, where the suffix identifies the provider.
function isPublicRoute(fileName: string): boolean {
  const normalized = fileName.replaceAll('\\', '/');
  const base = path.posix.basename(normalized);
  const slug =
    SVELTEKIT_PAGE_SERVER.test(base) || /^route\.[cm]?[jt]s$/.test(base)
      ? path.posix.basename(path.posix.dirname(normalized))
      : path.posix.basename(base, path.posix.extname(base));
  const parts = slug.toLowerCase().split('.');
  if (parts.length === 2 && (parts[0] === 'webhook' || parts[0] === 'webhooks')) return true;
  const leaf = parts.filter((part) => part !== '_index').at(-1) ?? '';
  return (
    PUBLIC_ROUTE_WORDS.has(leaf) ||
    SPLIT_SIGN_IN_UP.test(leaf) ||
    leaf.split(/[^a-z0-9]+/).some((word) => word !== 'auth' && PUBLIC_ROUTE_WORDS.has(word))
  );
}

function report(action: ActionFunction, anchor: Node, context: SecurityRuleContext, reason?: string): void {
  if (!hasUnguardedWrite(action, context.checker)) return;
  context.report(action.getSourceFile() === context.sourceFile ? action : anchor, RULE_ID, MESSAGE, reason);
}

function checkRemixAction(sourceFile: SourceFile, exports: Map<string, Node>, context: SecurityRuleContext): void {
  const published = exports.get('action');
  if (!published) return;
  const isRemixRoute =
    importsModule(sourceFile, REMIX_MODULE) ||
    importsModule(sourceFile, /^\.\/\+types\//) ||
    REMIX_ROUTE_PATH.test(sourceFile.fileName);
  if (!isRemixRoute) return;
  const action = resolveRouteValue(published, context.checker);
  if (!actionFunction(action)) return;
  const reason = [...ROUTE_MIDDLEWARE_EXPORTS].some((name) => exports.has(name)) ? MIDDLEWARE_REASON : undefined;
  report(action, published, context, reason);
}

// The TypeScript 7 program lists its project sources only through getToolingSourceFiles.
function sourceFilesOf(program: ProgramAdapter): readonly SourceFile[] {
  return program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
}

// Any `hooks.server` file that reads a session or redirects may gate every route.
function hooksMayGateRoutes(program: ProgramAdapter): boolean {
  let gated = hooksAuthByProgram.get(program);
  if (gated === undefined) {
    gated = sourceFilesOf(program).some(
      (file) => SVELTEKIT_HOOKS.test(path.basename(file.fileName)) && /auth|session|user|redirect/i.test(file.text),
    );
    hooksAuthByProgram.set(program, gated);
  }
  return gated;
}

function checkSvelteKitActions(sourceFile: SourceFile, exports: Map<string, Node>, context: SecurityRuleContext): void {
  const published = exports.get('actions');
  if (!published || !SVELTEKIT_PAGE_SERVER.test(path.basename(sourceFile.fileName))) return;
  const actions = resolveRouteValue(published, context.checker);
  if (!ts.isObjectLiteralExpression(actions)) return;
  const reason = hooksMayGateRoutes(context.program) ? HOOKS_REASON : undefined;
  for (const property of actions.properties) {
    const written = ts.isPropertyAssignment(property)
      ? unwrapExpression(property.initializer)
      : ts.isShorthandPropertyAssignment(property)
        ? property.name
        : property;
    const action = resolveRouteValue(written, context.checker);
    if (actionFunction(action)) report(action, published, context, reason);
  }
}

function checkRouteActions(sourceFile: SourceFile, context: SecurityRuleContext): void {
  if (!/\baction/.test(sourceFile.text) || isPublicRoute(sourceFile.fileName)) return;
  const exports = routeExports(sourceFile);
  checkRemixAction(sourceFile, exports, context);
  checkSvelteKitActions(sourceFile, exports, context);
}

export { checkRouteActions };
