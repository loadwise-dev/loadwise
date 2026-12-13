import { symbolOf } from '../../shared/analysis/ast-semantics.js';
import { testPathKindInProject } from '../../shared/analysis/execution-context.js';
import { ts } from '../../shared/analysis/compiler.js';
import { modulePathOf } from '../analysis/call-syntax.js';
import { testRelativePath } from '../request/node-fs-context.js';
import { isFunctionLikeDeclaration } from '../request/request-handlers.js';
import { isLibraryTransactionCall } from './library-transactions.js';
import { declarationOf, isInPackages } from './package-declarations.js';
import { typeormDriverDialect } from './transaction-context-routing.js';
import type { TypeormDialect } from './transaction-context-routing.js';
import { transactionSpans } from './transaction-spans.js';
import {
  awaitedWorkConsumer,
  callsPassingFunction,
  isAmbient,
  isAwaited,
  isReturned,
  isReturnedFunction,
  isUnusedLocalFunction,
  isWriteSql,
  localBindingName,
  outermostWrapper,
  staticSqlText,
} from './transaction-flow.js';
import type {
  CallExpression,
  Expression,
  FunctionLikeDeclaration,
  Identifier,
  Node,
  PrivateIdentifier,
} from 'typescript';
import type {
  CheckerAdapter,
  PerformanceRuleContext,
  ReportDetails,
  SymbolAdapter,
  TypeAdapter,
} from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

/** Slow external or CPU work awaited inside a transaction. */
interface SlowWork {
  label: string;
  kind: 'io' | 'cpu';
}

/** A write through a repository or manager that is not bound to the surrounding transaction. */
interface EscapedWrite {
  label: string;
  kind: 'escape';
  receiverKind: string | undefined;
}

type ClassifiedWork = SlowWork | EscapedWrite;

/** The work found, with the project functions the awaited call went through to reach it. */
type FoundWork = ClassifiedWork & { via: string[] };

type WorkClassifier = (call: CallExpression, checker: CheckerAdapter) => ClassifiedWork | undefined;

/**
 * The innermost transaction around a node, and the names its client and manager are reachable
 * under.
 */
interface EnclosingTransaction {
  client: string | undefined;
  clientBinding: SymbolAdapter | undefined;
  manager: string | undefined;
  // The call that opened the transaction: the callback's `transaction(...)` or the span's start.
  opener: CallExpression;
  // The callback the transaction runs, when it was opened with one.
  callback: FunctionLikeDeclaration | undefined;
  // The node sits in a catch or finally block that rolls back the transaction after it.
  beforeHandlerRollback: boolean;
  // An unmanaged range: where it stays open, so an ended range is not a nesting parent later on.
  span?: { start: number; end: number; committed: readonly { from: number; to: number }[] };
}

const AXIOS_PACKAGES = ['axios/'];
const HTTP_CLIENT_PACKAGES = [
  'got/',
  'ky/',
  'undici/',
  'node-fetch/',
  '@types/node-fetch/',
  'cross-fetch/',
  'superagent/',
  '@types/superagent/',
];
// Callback-style transactions whose receiver type comes from the ORM or driver package.
const MANAGED_TRANSACTION_METHODS: Readonly<Record<string, readonly string[]>> = {
  transaction: ['typeorm/', 'sequelize/', 'sequelize-typescript/', 'knex/', 'drizzle-orm/'],
  withTransaction: ['mongoose/', 'mongodb/'],
  transactional: ['@mikro-orm/'],
};
const MAILER_PACKAGES = ['nodemailer/', '@types/nodemailer/'];
const AWS_PACKAGES = ['@aws-sdk/', '@smithy/', 'aws-sdk/'];
const SUPABASE_STORAGE_PACKAGES = ['@supabase/storage-js/'];
const SUPABASE_STORAGE_METHODS = new Set([
  'upload',
  'uploadToSignedUrl',
  'update',
  'download',
  'remove',
  'copy',
  'move',
]);
const FS_WRITE_METHODS = new Set(['writeFile', 'appendFile', 'copyFile', 'rename', 'unlink', 'rm', 'mkdir']);
const PASSWORD_HASH_PACKAGES = [
  'bcrypt/',
  '@types/bcrypt/',
  'bcryptjs/',
  '@types/bcryptjs/',
  'argon2/',
  '@node-rs/bcrypt/',
  '@node-rs/argon2/',
];
const PASSWORD_HASH_METHODS = new Set(['hash', 'compare', 'verify']);
const TYPEORM_PACKAGES = ['typeorm/'];
const TYPEORM_WRITE_METHODS = new Set([
  'save',
  'insert',
  'update',
  'upsert',
  'delete',
  'remove',
  'softDelete',
  'softRemove',
  'restore',
  'recover',
  'increment',
  'decrement',
  'clear',
]);
const RECEIVER_KINDS: Readonly<Record<string, string>> = { Repository: 'repository', EntityManager: 'manager' };
// A project method that calls a project method that does the IO is the realistic service ->
// provider shape.
const PROJECT_RESOLUTION_DEPTH = 2;

function calledName(callee: Expression): Identifier | PrivateIdentifier | undefined {
  if (ts.isPropertyAccessExpression(callee)) return callee.name;
  if (ts.isIdentifier(callee)) return callee;
}

function isGlobalFetch(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  const onGlobalObject =
    ts.isPropertyAccessExpression(callee) &&
    ts.isIdentifier(callee.expression) &&
    callee.expression.text === 'globalThis';
  const fetchName = ts.isIdentifier(callee) ? callee : onGlobalObject ? callee.name : undefined;
  if (fetchName?.text !== 'fetch') return false;
  const declarations = checker.getSymbolAtLocation(fetchName)?.declarations;
  return !declarations?.length || declarations.every((declaration) => declaration.getSourceFile().isDeclarationFile);
}

const FS_PROMISES_MODULES = new Set(['promises', 'fs/promises', 'node:fs/promises']);

function isFsPromisesDeclaration(declaration: Node): boolean {
  if (!declaration || !modulePathOf(declaration)?.startsWith('@types/node/')) return false;
  for (let parent = declaration.parent; parent; parent = parent.parent) {
    if (ts.isModuleDeclaration(parent) && FS_PROMISES_MODULES.has(parent.name.text)) return true;
  }
  return false;
}

// Names the network or file IO a call performs, or returns undefined for anything else.
function externalLabel(call: CallExpression, checker: CheckerAdapter): string | undefined {
  if (isGlobalFetch(call, checker)) return 'fetch';
  const name = calledName(ts.skipOuterExpressions(call.expression))?.text;
  const declaration = declarationOf(call, checker);
  if (!declaration || !name) return;
  if (isInPackages(declaration, AXIOS_PACKAGES)) return 'axios';
  const httpClient = HTTP_CLIENT_PACKAGES.find((packageName) => isInPackages(declaration, [packageName]));
  if (httpClient) return httpClient.replace(/^@types\//, '').replace('/', '');
  if (name === 'sendMail' && isInPackages(declaration, MAILER_PACKAGES)) return 'nodemailer sendMail';
  if (name === 'send' && isInPackages(declaration, AWS_PACKAGES)) return 'AWS SDK send';
  if (SUPABASE_STORAGE_METHODS.has(name) && isInPackages(declaration, SUPABASE_STORAGE_PACKAGES)) {
    return `Supabase storage ${name}`;
  }
  if (FS_WRITE_METHODS.has(name) && isFsPromisesDeclaration(declaration)) return `fs.promises.${name}`;
}

// Password hashing deliberately burns tens to hundreds of milliseconds of CPU per call.
function passwordHashLabel(call: CallExpression, checker: CheckerAdapter): string | undefined {
  const name = calledName(ts.skipOuterExpressions(call.expression))?.text;
  if (!name || !PASSWORD_HASH_METHODS.has(name)) return;
  const declaration = declarationOf(call, checker);
  if (!declaration || !isInPackages(declaration, PASSWORD_HASH_PACKAGES)) return;
  const modulePath = modulePathOf(declaration);
  if (modulePath === undefined) return;
  const [scopeOrName, scopedName] = modulePath.replace(/^@types\//, '').split('/');
  return `${scopeOrName.startsWith('@') ? `${scopeOrName}/${scopedName}` : scopeOrName} ${name}`;
}

function slowWork(call: CallExpression, checker: CheckerAdapter): SlowWork | undefined {
  const io = externalLabel(call, checker);
  if (io) return { label: io, kind: 'io' };
  const hash = passwordHashLabel(call, checker);
  if (hash) return { label: hash, kind: 'cpu' };
}

// `this.repository`, an imported repository or a module-level data source: never the transaction's
// own manager.
function isSharedReceiver(expression: Expression, checker: CheckerAdapter): boolean {
  let root = ts.skipOuterExpressions(expression);
  while (ts.isPropertyAccessExpression(root) || ts.isCallExpression(root) || ts.isElementAccessExpression(root)) {
    root = ts.skipOuterExpressions(root.expression);
  }
  if (root.kind === ts.SyntaxKind.ThisKeyword) return true;
  if (!ts.isIdentifier(root)) return false;
  const [declaration] = checker.getSymbolAtLocation(root)?.declarations ?? [];
  if (!declaration) return false;
  if (ts.isImportSpecifier(declaration) || ts.isImportClause(declaration) || ts.isNamespaceImport(declaration))
    return true;
  return (
    ts.isVariableDeclaration(declaration) &&
    ts.isVariableDeclarationList(declaration.parent) &&
    ts.isVariableStatement(declaration.parent.parent) &&
    ts.isSourceFile(declaration.parent.parent.parent)
  );
}

// MySQL reads `#` to the end of the line and backslash escapes in strings while the other dialects
// read operators there, so an unknown dialect reports a write only when both readings agree.
function writesSql(sql: string, dialect: TypeormDialect): boolean {
  if (dialect === 'mysql') return isWriteSql(sql, true);
  if (dialect === 'other') return isWriteSql(sql, false);
  return isWriteSql(sql, false) && isWriteSql(sql, true);
}

// A TypeORM write through a repository or manager that is not bound to the surrounding transaction.
function escapedWrite(
  call: CallExpression,
  checker: CheckerAdapter,
  dialect: TypeormDialect = 'other',
): EscapedWrite | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !isSharedReceiver(callee.expression, checker)) return;
  const name = callee.name.text;
  if (name === 'query') {
    const sql = staticSqlText(call.arguments[0]);
    if (sql === undefined || !writesSql(sql, dialect)) return;
  } else if (!TYPEORM_WRITE_METHODS.has(name)) return;
  const declaration = declarationOf(call, checker);
  if (!declaration || !isInPackages(declaration, TYPEORM_PACKAGES)) return;
  // A fix needs to know whether to bind a repository to the transaction or to swap a manager for
  // the transaction's.
  const owner = declaration.parent;
  const ownerName = ts.isClassLike(owner) || ts.isInterfaceDeclaration(owner) ? owner.name?.text : undefined;
  const receiverKind = ownerName === undefined ? undefined : RECEIVER_KINDS[ownerName];
  return { label: `${callee.getText()}()`, kind: 'escape', receiverKind };
}

function functionBodyOf(declaration: Node): Node | undefined {
  if (ts.isVariableDeclaration(declaration) || ts.isPropertyDeclaration(declaration)) {
    const initializer = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
    return initializer && isFunctionLikeDeclaration(initializer) ? initializer.body : undefined;
  }
  return isFunctionLikeDeclaration(declaration) ? declaration.body : undefined;
}

function isProjectDeclaration(declaration: Node): boolean {
  return !declaration.getSourceFile().isDeclarationFile && modulePathOf(declaration) === undefined;
}

function nameOfDeclaration(declaration: Node): string {
  const name =
    ts.isFunctionDeclaration(declaration) ||
    ts.isMethodDeclaration(declaration) ||
    ts.isVariableDeclaration(declaration) ||
    ts.isPropertyDeclaration(declaration)
      ? declaration.name
      : undefined;
  return name && ts.isIdentifier(name) ? name.text : 'function';
}

// Finds work `classify` recognizes that a function body awaits (or returns) directly, descending
// through project calls up to `depth` hops.
function findWork(
  body: Node,
  classify: WorkClassifier,
  checker: CheckerAdapter,
  depth: number,
  visiting: Set<Node>,
): FoundWork | undefined {
  let found: FoundWork | undefined;
  (function visit(node: Node): void {
    if (found || (node !== body && ts.isFunctionLike(node))) return;
    if (ts.isCallExpression(node) && (isAwaited(node) || isReturned(node)))
      found = workOf(node, classify, checker, depth, visiting);
    if (!found) ts.forEachChild(node, visit);
  })(body);
  return found;
}

function workOf(
  call: CallExpression,
  classify: WorkClassifier,
  checker: CheckerAdapter,
  depth: number,
  visiting: Set<Node>,
): FoundWork | undefined {
  const work = classify(call, checker);
  if (work) return { ...work, via: [] };
  if (depth === 0) return;
  const declaration = declarationOf(call, checker);
  const body = declaration && isProjectDeclaration(declaration) ? functionBodyOf(declaration) : undefined;
  if (!declaration || !body || visiting.has(declaration)) return;
  visiting.add(declaration);
  const inner = findWork(body, classify, checker, depth - 1, visiting);
  visiting.delete(declaration);
  return inner && { ...inner, via: [nameOfDeclaration(declaration), ...inner.via] };
}

function typeFromPackages(type: TypeAdapter, packages: readonly string[]): boolean {
  const symbols = [type.getSymbol(), type.aliasSymbol].filter(
    (symbol): symbol is SymbolAdapter => symbol !== undefined,
  );
  return symbols.some((symbol) => symbol.declarations?.some((declaration) => isInPackages(declaration, packages)));
}

function isTransactionCall(call: CallExpression, checker: CheckerAdapter): boolean {
  if (isLibraryTransactionCall(call, checker)) return true;
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return false;
  if (callee.name.text === '$transaction') return true;
  const packages = MANAGED_TRANSACTION_METHODS[callee.name.text];
  if (!packages) return false;
  return typeFromPackages(checker.getTypeAtLocation(callee.expression), packages);
}

function hasBody(fn: FunctionLikeDeclaration): fn is FunctionWithBody {
  return fn.body !== undefined;
}

function enclosingFunction(node: Node): FunctionLikeDeclaration | undefined {
  for (let parent = node.parent; parent; parent = parent.parent) if (isFunctionLikeDeclaration(parent)) return parent;
}

function enclosingHandlers(node: Node, owner: Node): Node[] {
  const handlers: Node[] = [];
  for (
    let child: Node = node, parent: Node | undefined = node.parent;
    parent && parent !== owner;
    child = parent, parent = parent.parent
  ) {
    if (ts.isCatchClause(parent) || (ts.isTryStatement(parent) && parent.finallyBlock === child)) handlers.push(child);
  }
  return handlers;
}

const DEFERRING_SCHEDULERS = new Set(['setImmediate', 'setTimeout', 'setInterval', 'queueMicrotask']);

// A callback handed to a timer or microtask scheduler runs after the transaction callback has
// returned, so its work does not hold the transaction open.
function isDeferredCallback(callback: Node, checker: CheckerAdapter): boolean {
  const call = callback.parent;
  if (!ts.isCallExpression(call) || call.arguments[0] !== callback) return false;
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee)) return DEFERRING_SCHEDULERS.has(callee.text) && isAmbient(callee, checker);
  if (!ts.isPropertyAccessExpression(callee) || !ts.isIdentifier(callee.expression)) return false;
  const owner = callee.expression.text;
  const scheduled =
    (owner === 'process' && callee.name.text === 'nextTick') ||
    (owner === 'globalThis' && DEFERRING_SCHEDULERS.has(callee.name.text));
  return scheduled && isAmbient(callee.name, checker);
}

// The innermost transaction around `node`, with the name of its client: the callback parameter of a
// `transaction(...)` call, or a TypeORM QueryRunner between startTransaction() and
// commitTransaction().
// The transaction calls a callback runs in: passed inline, or by the name of a local function.
function callbackOpeners(callback: FunctionLikeDeclaration, checker: CheckerAdapter): CallExpression[] {
  const call = outermostWrapper(callback).parent;
  if (ts.isCallExpression(call) && call.arguments.some((argument) => ts.skipOuterExpressions(argument) === callback))
    return isTransactionCall(call, checker) ? [call] : [];
  return callsPassingFunction(callback, checker).filter((candidate) => isTransactionCall(candidate, checker));
}

// The call that invokes the `name` binding at `node`: `work()` for the reference in an awaited call.
function invocationOf(
  node: Node,
  name: Identifier,
  symbol: SymbolAdapter,
  checker: CheckerAdapter,
): CallExpression | undefined {
  if (!ts.isIdentifier(node) || node.text !== name.text || checker.getSymbolAtLocation(node) !== symbol) return;
  let callee: Node = node;
  while (callee.parent && ts.isOuterExpression(callee.parent)) callee = callee.parent;
  const parent = callee.parent;
  return parent && ts.isCallExpression(parent) && parent.expression === callee ? parent : undefined;
}

// A function the transaction callback returns can still run inside it: the callback awaits a call to
// the same local helper. Work the helper awaits in that invocation is transaction work.
function invokedInTransaction(fn: FunctionLikeDeclaration, checker: CheckerAdapter): boolean {
  const name = localBindingName(fn);
  const symbol = name && checker.getSymbolAtLocation(name);
  const scope = name && ts.findAncestor(outermostWrapper(fn).parent, (ancestor) => ts.isFunctionLike(ancestor));
  if (!name || !symbol || !scope) return false;
  return !!(function visit(child: Node): true | undefined {
    if (child !== scope && ts.isFunctionLike(child)) return;
    const invocation = invocationOf(child, name, symbol, checker);
    if (invocation && isAwaited(invocation) && calledInsideTransaction(invocation, checker)) return true;
    return ts.forEachChild(child, visit);
  })(scope);
}

// The awaited invocation of a helper the callback also returns reports the same work the helper body
// holds; the project-call resolution reports it once, at that invocation.
function reportedThroughInvocation(node: CallExpression, checker: CheckerAdapter): boolean {
  const fn = enclosingFunction(node);
  return !!fn && isReturnedFunction(fn, checker) && invokedInTransaction(fn, checker);
}

function calledInsideTransaction(call: CallExpression, checker: CheckerAdapter): boolean {
  for (let parent = call.parent; parent; parent = parent.parent) {
    if (isFunctionLikeDeclaration(parent) && callbackOpeners(parent, checker).length > 0) return true;
  }
  return false;
}

function enclosingTransactions(node: Node, checker: CheckerAdapter): EnclosingTransaction[] {
  for (let parent = node.parent; parent; parent = parent.parent) {
    if (!isFunctionLikeDeclaration(parent)) continue;
    if (isDeferredCallback(parent, checker)) return [];
    // A returned function's body runs after the callback, unless the callback also awaits it.
    if (isReturnedFunction(parent, checker) && !invokedInTransaction(parent, checker)) return [];
    const openers = callbackOpeners(parent, checker);
    if (openers.length === 0) {
      // Work inside a nested function only runs on this path when something can invoke it there, so a
      // local function no reference outside its own body reaches does not inherit the transaction.
      if (isUnusedLocalFunction(parent, checker)) return [];
      continue;
    }
    const [parameter] = parent.parameters;
    const client = parameter && ts.isIdentifier(parameter.name) ? parameter.name : undefined;
    const clientBinding = client && symbolOf(client, checker);
    return openers.map((opener) => ({
      client: client?.text,
      clientBinding,
      manager: client?.text,
      opener,
      callback: parent,
      beforeHandlerRollback: false,
    }));
  }
  const owner = enclosingFunction(node);
  if (!owner || !hasBody(owner)) return [];
  // In a catch or finally block, the transaction is still open only until a rollback or commit there.
  const handlers = enclosingHandlers(node, owner);
  const position = node.getStart();
  const span = transactionSpans(owner, checker).find(
    ({ start, end, committed }) =>
      start <= position &&
      node.end <= end &&
      (!handlers.length || handlers.some((handler) => handler.pos <= end && end <= handler.end)) &&
      !committed.some(({ from, to }) => from <= position && node.end <= to),
  );
  if (!span) return [];
  return [
    {
      client: span.client,
      clientBinding: span.clientBinding,
      manager: `${span.client}.manager`,
      opener: span.opener,
      callback: undefined,
      beforeHandlerRollback: handlers.length > 0 && span.rollback,
      span: { start: span.start, end: span.end, committed: span.committed },
    },
  ];
}

// Property keys and computed element-access indices do not refer to transaction bindings. Shorthand values do.
function mentions(node: Node, bindings: ReadonlySet<SymbolAdapter>, checker: CheckerAdapter): boolean {
  if (ts.isIdentifier(node)) {
    const binding = symbolOf(node, checker);
    return binding !== undefined && bindings.has(binding);
  }
  return !!ts.forEachChild(node, (child) => {
    const isPropertyKey =
      (ts.isPropertyAccessExpression(node) && child === node.name) ||
      (ts.isElementAccessExpression(node) && child === node.argumentExpression) ||
      (ts.isPropertyAssignment(node) && child === node.name);
    return (!isPropertyKey && mentions(child, bindings, checker)) || undefined;
  });
}

// A call handed the transaction client is DB work on that transaction, not an external call.
function describeTarget(io: FoundWork, call: CallExpression): string {
  if (io.via.length === 0) return `\`${io.label}\``;
  const written = ts.skipOuterExpressions(call.expression).getText();
  return `\`${written}()\`, which reaches \`${io.label}\` through ${io.via.map((name) => `\`${name}()\``).join(' -> ')},`;
}

function message(work: FoundWork, call: CallExpression, manager: string | undefined): string {
  const target = describeTarget(work, call);
  if (work.kind === 'escape') {
    const handle = manager ? `\`${manager}\`` : "the TypeORM transaction's manager";
    const example = manager ? ` (for example \`${manager}.getRepository(Entity)\`)` : '';
    return `Awaiting ${target} inside a database transaction writes through a TypeORM repository or manager that is not bound to the transaction, so the write autocommits on another pooled connection. It is not rolled back when the transaction fails, it can block on rows this transaction has locked, and each request holds two connections. Run it through ${handle}${example}, or pass ${handle} to the helper that writes.`;
  }
  if (work.kind === 'cpu') {
    return `Awaiting ${target} inside a database transaction callback keeps the transaction's pooled connection and its row or advisory locks held for the whole password hash, tens to hundreds of milliseconds of CPU. Concurrent writers queue on those locks and the pool drains under load. Compute the hash before opening the transaction and pass the result in.`;
  }
  return `Awaiting ${target} inside a database transaction callback keeps the transaction's pooled connection and its row or advisory locks held until the external call returns. Slow upstreams exhaust the pool and serialize writers. Do the call before opening the transaction, or after commit (write an outbox row for side effects that must follow the data). Caveat: a side effect cannot roll back with the transaction, so a failure after it needs compensation.`;
}

/**
 * The transaction a call runs in when the transaction waits for it, including calls joined into
 * an aggregate that the transaction callback awaits or returns.
 */
function awaitedTransactions(node: Node, checker: CheckerAdapter): EnclosingTransaction[] {
  let transactions: EnclosingTransaction[] | undefined;
  const isReturnedFromTransaction = (work: Node) => {
    transactions = enclosingTransactions(node, checker);
    return transactions.some((transaction) => transaction.callback && transaction.callback === enclosingFunction(work));
  };
  const consumer = awaitedWorkConsumer(node, checker, isReturnedFromTransaction);
  if (!consumer) return [];
  const declared = transactions ?? enclosingTransactions(node, checker);
  if (declared.length === 0) return [];
  if (consumer === node) return declared;
  const consumed = enclosingTransactions(consumer, checker);
  return consumed.filter((candidate) => declared.some((origin) => origin.opener === candidate.opener));
}

// The transaction's TypeORM manager, when the callback or the QueryRunner span really provides one.
// Another library passes its own transaction object (postgres.js hands the callback a
// `TransactionSql`), which has no `getRepository` or `withRepository`, so the manager fix cannot
// target it.
function typeormManager(transaction: EnclosingTransaction, checker: CheckerAdapter): string | undefined {
  if (!transaction.callback) {
    const declaration = declarationOf(transaction.opener, checker);
    return declaration && isInPackages(declaration, TYPEORM_PACKAGES) ? transaction.manager : undefined;
  }
  const [parameter] = transaction.callback.parameters;
  if (!parameter || !ts.isIdentifier(parameter.name)) return;
  return typeFromPackages(checker.getTypeAtLocation(parameter), TYPEORM_PACKAGES) ? parameter.name.text : undefined;
}

function check(node: CallExpression, context: PerformanceRuleContext): void {
  if (testPathKindInProject(node.getSourceFile().fileName, testRelativePath)) return;
  const transactions = awaitedTransactions(node, context.checker);
  // Checked only for calls a transaction waits for: it walks the scope around the enclosing function.
  if (transactions.length === 0 || reportedThroughInvocation(node, context.checker)) return;
  const dialect = typeormDriverDialect(context.program, context.checker, node.getSourceFile());
  const reportNode = calledName(ts.skipOuterExpressions(node.expression)) ?? node;
  for (const transaction of transactions) {
    if (transaction.clientBinding) {
      const bindings = new Set([transaction.clientBinding]);
      if (node.arguments.some((argument) => mentions(argument, bindings, context.checker))) continue;
    }
    const work =
      workOf(node, slowWork, context.checker, PROJECT_RESOLUTION_DEPTH, new Set()) ??
      (transaction.beforeHandlerRollback
        ? undefined
        : workOf(
            node,
            (call, checker) => escapedWrite(call, checker, dialect),
            context.checker,
            PROJECT_RESOLUTION_DEPTH,
            new Set(),
          ));
    if (!work) continue;
    const rule = work.kind === 'escape' ? 'typeorm-transaction-client-escape' : 'external-call-in-transaction';
    const manager = work.kind === 'escape' ? typeormManager(transaction, context.checker) : undefined;
    const receiverDetails: ReportDetails | undefined =
      manager !== undefined && work.kind === 'escape' && work.via.length === 0 && work.receiverKind
        ? { transactionReceiver: work.receiverKind, transactionManager: manager }
        : undefined;
    context.report(reportNode, rule, message(work, node, manager), undefined, receiverDetails);
    return;
  }
}

export { awaitedTransactions, check, enclosingTransactions, isSharedReceiver, mentions, transactionSpans };
