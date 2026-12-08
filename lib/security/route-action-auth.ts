// server-action-missing-auth for file-routed form actions: Remix / React Router `action` exports and
// SvelteKit `actions` objects that update or delete data without any sign of an auth check.
import path from 'node:path';
import { ts } from '../performance/engine/compiler.js';
import { staticMemberName } from '../shared/analysis/ast-semantics.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  MethodDeclaration,
  Node,
  ObjectLiteralExpression,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { ProgramAdapter, SecurityRuleContext } from '../shared/types.js';

type ActionFunction = FunctionDeclaration | FunctionExpression | ArrowFunction | MethodDeclaration;

const RULE_ID = 'server-action-missing-auth';
const REMIX_MODULE = /^(?:@remix-run\/.+|react-router|@react-router\/.+)$/;
const REMIX_ROUTE_PATH = /(?:^|[/\\])app[/\\]routes[/\\]/;
const ROUTES_SEGMENT = '/routes/';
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
      value.properties.some((property) => property.name !== undefined && property.name.getText() === 'where')
    );
  });
}

function isChainedWrite(call: CallExpression, method: string): boolean {
  if (!CHAINED_WRITE_METHODS.has(method)) return false;
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return false;
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (ts.isCallExpression(receiver) && KNEX_FILTERS.has(callName(receiver) ?? '')) return true;
  const next = call.parent;
  return (
    method !== 'del' &&
    call.arguments.length === 1 &&
    ts.isPropertyAccessExpression(next) &&
    next.expression === call &&
    DRIZZLE_CHAIN_NEXT.has(next.name.text)
  );
}

function isDataWrite(call: CallExpression): boolean {
  const method = callName(call);
  if (!method || !ts.isPropertyAccessExpression(ts.skipOuterExpressions(call.expression))) return false;
  if (NAMED_WRITE_METHODS.has(method)) return true;
  if (WHERE_WRITE_METHODS.has(method) && hasWhereObject(call)) return true;
  return isChainedWrite(call, method);
}

function receiverName(call: CallExpression): string | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const receiver = ts.skipOuterExpressions(callee.expression);
  return ts.isIdentifier(receiver) ? receiver.text : undefined;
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

function isAuthEvidence(node: Node): boolean {
  if (isLocalsAuthRead(node)) return true;
  if (!ts.isCallExpression(node)) return false;
  const name = callName(node);
  const receiver = receiverName(node);
  return Boolean((name && AUTH_NAME.test(name)) || (receiver && AUTH_NAME.test(receiver)));
}

function containsAuthEvidence(root: Node): boolean {
  let found = false;
  (function visit(node: Node): void {
    found ||= isAuthEvidence(node);
    if (!found) ts.forEachChild(node, visit);
  })(root);
  return found;
}

// The first update or delete in source order runs with no auth check before it (or inside its own
// arguments). Whether that check really controls the write is not proven: any earlier check counts.
function hasUnguardedWrite(action: ActionFunction): boolean {
  let authSeen = false;
  let decided = false;
  let unguarded = false;
  (function visit(node: Node): void {
    if (decided) return;
    if (isAuthEvidence(node)) {
      authSeen = true;
      return;
    }
    if (ts.isCallExpression(node) && isDataWrite(node)) {
      decided = true;
      unguarded = !authSeen && !containsAuthEvidence(node);
      return;
    }
    ts.forEachChild(node, visit);
  })(action);
  return unguarded;
}

function isFunctionValue(node: Node | undefined): node is FunctionExpression | ArrowFunction {
  return node !== undefined && (ts.isFunctionExpression(node) || ts.isArrowFunction(node));
}

function isExported(declaration: FunctionDeclaration | VariableDeclaration): boolean {
  return (ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export) !== 0;
}

interface RouteValues {
  // Top-level functions and initialized variables by name, exported or not.
  locals: Map<string, Node>;
  // Exported values by exported name, including `export { handler as action }`.
  exports: Map<string, Node>;
}

function routeValues(sourceFile: SourceFile): RouteValues {
  const locals = new Map<string, Node>();
  const exports = new Map<string, Node>();
  const add = (name: string, value: Node, exported: boolean) => {
    locals.set(name, value);
    if (exported) exports.set(name, value);
  };
  for (const statement of sourceFile.statements) {
    if (ts.isFunctionDeclaration(statement) && statement.name)
      add(statement.name.text, statement, isExported(statement));
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (ts.isIdentifier(declaration.name) && declaration.initializer) {
        add(declaration.name.text, ts.skipOuterExpressions(declaration.initializer), isExported(declaration));
      }
    }
  }
  for (const statement of sourceFile.statements) {
    if (!ts.isExportDeclaration(statement) || statement.moduleSpecifier || statement.isTypeOnly) continue;
    const clause = statement.exportClause;
    if (!clause || !ts.isNamedExports(clause)) continue;
    for (const element of clause.elements) {
      const value = locals.get((element.propertyName ?? element.name).text);
      if (value) exports.set(element.name.text, value);
    }
  }
  return { locals, exports };
}

// A handler written inline, or a reference (`remove: removeNote`, `{ remove }`) to a top-level one.
function resolveHandler(value: Node, locals: Map<string, Node>): Node {
  return ts.isIdentifier(value) ? (locals.get(value.text) ?? value) : value;
}

function importsModule(sourceFile: SourceFile, pattern: RegExp): boolean {
  return sourceFile.statements.some(
    (statement) =>
      ts.isImportDeclaration(statement) &&
      ts.isStringLiteral(statement.moduleSpecifier) &&
      pattern.test(statement.moduleSpecifier.text),
  );
}

// Only the part below `routes/` names the route; the folders above it are the project's own.
function isPublicRoute(fileName: string): boolean {
  const normalized = fileName.replaceAll('\\', '/');
  const routesIndex = normalized.lastIndexOf(ROUTES_SEGMENT);
  const route = routesIndex >= 0 ? normalized.slice(routesIndex + ROUTES_SEGMENT.length) : path.basename(fileName);
  return (
    SPLIT_SIGN_IN_UP.test(route) ||
    route.split(/[^a-z0-9]+/i).some((word) => PUBLIC_ROUTE_WORDS.has(word.toLowerCase()))
  );
}

function report(action: ActionFunction, context: SecurityRuleContext, reason?: string): void {
  if (hasUnguardedWrite(action)) context.report(action, RULE_ID, MESSAGE, reason);
}

function checkRemixAction(sourceFile: SourceFile, { exports }: RouteValues, context: SecurityRuleContext): void {
  const action = exports.get('action');
  if (!action || !(ts.isFunctionDeclaration(action) || isFunctionValue(action))) return;
  if ([...ROUTE_MIDDLEWARE_EXPORTS].some((name) => exports.has(name))) return;
  const isRemixRoute =
    importsModule(sourceFile, REMIX_MODULE) ||
    importsModule(sourceFile, /^\.\/\+types\//) ||
    REMIX_ROUTE_PATH.test(sourceFile.fileName);
  if (isRemixRoute) report(action, context);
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

function actionsObject(exports: Map<string, Node>): ObjectLiteralExpression | undefined {
  const value = exports.get('actions');
  return value && ts.isObjectLiteralExpression(value) ? value : undefined;
}

function checkSvelteKitActions(sourceFile: SourceFile, values: RouteValues, context: SecurityRuleContext): void {
  const actions = actionsObject(values.exports);
  if (!actions || !SVELTEKIT_PAGE_SERVER.test(path.basename(sourceFile.fileName))) return;
  const reason = hooksMayGateRoutes(context.program) ? HOOKS_REASON : undefined;
  for (const property of actions.properties) {
    const written = ts.isPropertyAssignment(property)
      ? ts.skipOuterExpressions(property.initializer)
      : ts.isShorthandPropertyAssignment(property)
        ? property.name
        : property;
    const action = resolveHandler(written, values.locals);
    if (ts.isMethodDeclaration(action) || ts.isFunctionDeclaration(action) || isFunctionValue(action)) {
      report(action, context, reason);
    }
  }
}

function checkRouteActions(sourceFile: SourceFile, context: SecurityRuleContext): void {
  if (!/\baction/.test(sourceFile.text) || isPublicRoute(sourceFile.fileName)) return;
  const values = routeValues(sourceFile);
  checkRemixAction(sourceFile, values, context);
  checkSvelteKitActions(sourceFile, values, context);
}

export { checkRouteActions };
