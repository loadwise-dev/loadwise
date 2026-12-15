// Database connections held by something other than a pool checkout, for `db-pool-client-not-released`: unmanaged
// transactions (Knex, Sequelize, Kysely), postgres.js reserved connections and MongoDB sessions. Each holds a pooled
// connection or server session until its owner ends it, so the leak analysis in resource-leaks.ts applies unchanged.
import { ts } from '../shared/analysis/compiler.js';
import { calleeName, modulePathOf } from '../performance/analysis/call-syntax.js';
import { walkNodes } from './walk.js';
import { findingAt, inspectsOnly, isAccess } from './source-helpers.js';
import { outermostExpression, staticMemberName } from '../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, Identifier, NewExpression, Node, SourceFile } from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';

interface SessionCheckout {
  releaseMethods: ReadonlySet<string>;
  what: string;
  consequence: string;
  remedy: string;
  // What to do when the release can be skipped by an early return or error.
  bypassRemedy: string;
  // A use that keeps ownership with this code, such as passing the transaction in query options.
  borrows: (reference: Identifier, container: Node) => boolean;
}

const transactionEnd: ReadonlySet<string> = new Set(['commit', 'rollback']);
const transactionMessage = {
  releaseMethods: transactionEnd,
  consequence: 'its connection stays checked out with the transaction open and the pool can run out of connections',
  remedy: 'Commit it on success and roll it back in a catch or finally block.',
  bypassRemedy: 'Roll it back in a catch or finally block so every path ends the transaction.',
};

// The call a checkout is made with: `await knex.transaction()` gives `knex.transaction()`.
function checkoutCall(initializer: Expression): CallExpression | undefined {
  const call = ts.skipOuterExpressions(ts.isAwaitExpression(initializer) ? initializer.expression : initializer);
  return ts.isCallExpression(call) ? call : undefined;
}

function declaredIn(
  call: CallExpression | NewExpression,
  checker: CheckerAdapter,
  packages: readonly string[],
): boolean {
  const declaration = checker.getResolvedSignature(call)?.declaration;
  const path = declaration && modulePathOf(declaration);
  return path !== undefined && packages.some((name) => path.startsWith(name + '/'));
}

// `transaction()` and `transaction({ isolationLevel })` start an unmanaged transaction; a callback makes it managed.
function startsUnmanagedTransaction(call: CallExpression): boolean {
  const [options, ...rest] = call.arguments;
  return !options || (rest.length === 0 && ts.isObjectLiteralExpression(ts.skipOuterExpressions(options)));
}

function outerReference(reference: Node): Node {
  let node = reference;
  while (ts.isParenthesizedExpression(node.parent) || ts.isNonNullExpression(node.parent)) node = node.parent;
  return node;
}

// `trx('users')` and ``reserved`select 1` `` query through the connection without giving it away.
function queriesThrough(reference: Identifier): boolean {
  const node = outerReference(reference);
  const parent = node.parent;
  return (
    (ts.isCallExpression(parent) && parent.expression === node) ||
    (ts.isTaggedTemplateExpression(parent) && parent.tag === node)
  );
}

// `{ transaction: t }` or `{ session }` in a call's options, or `.transacting(trx)` / `.session(session)`.
function passedAsOption(
  reference: Identifier,
  optionNames: ReadonlySet<string>,
  methods: ReadonlySet<string>,
  checker: CheckerAdapter,
  packages: readonly string[],
) {
  const node = outerReference(reference);
  const parent = node.parent;
  if (ts.isCallExpression(parent) && parent.arguments.some((argument) => argument === node)) {
    const method = calleeName(parent);
    return method !== undefined && methods.has(method) && ts.isPropertyAccessExpression(parent.expression);
  }
  const property =
    ts.isShorthandPropertyAssignment(parent) || (ts.isPropertyAssignment(parent) && parent.initializer === node)
      ? parent
      : undefined;
  if (!property || !ts.isIdentifier(property.name) || !optionNames.has(property.name.text)) return false;
  const options = property.parent;
  const call = options.parent;
  return (
    ts.isCallExpression(call) &&
    call.arguments.includes(options) &&
    ts.isPropertyAccessExpression(ts.skipOuterExpressions(call.expression)) &&
    declaredIn(call, checker, packages)
  );
}

// A use inside a nested function belongs to whoever runs that function, except a callback the session runs itself
// (`session.withTransaction(async () => ...)`), which finishes before that call settles.
function runsInPlace(reference: Identifier, container: Node, ownCallbacks: ReadonlySet<string>): boolean {
  for (let current: Node | undefined = reference.parent; current && current !== container; current = current.parent) {
    if (!ts.isFunctionLike(current)) continue;
    const callback = outerReference(current);
    const call = callback.parent;
    if (!ts.isCallExpression(call) || !call.arguments.some((argument) => argument === callback)) return false;
    const callee = ts.skipOuterExpressions(call.expression);
    if (!ts.isPropertyAccessExpression(callee) || !ownCallbacks.has(callee.name.text)) return false;
    const receiver = ts.skipOuterExpressions(callee.expression);
    if (!ts.isIdentifier(receiver) || receiver.text !== reference.text) return false;
  }
  return true;
}

function borrowing(isBorrow: (reference: Identifier) => boolean, ownCallbacks: ReadonlySet<string> = new Set()) {
  return (reference: Identifier, container: Node) =>
    runsInPlace(reference, container, ownCallbacks) && isBorrow(reference);
}

const knexPackages = ['knex'];
const sequelizePackages = ['sequelize', '@sequelize/core'];
const mongoPackages = ['mongodb', 'mongoose'];
const noOptions: ReadonlySet<string> = new Set();
const knexMethods: ReadonlySet<string> = new Set(['transacting']);
const sequelizeOptions: ReadonlySet<string> = new Set(['transaction']);
const sessionOptions: ReadonlySet<string> = new Set(['session']);
const sessionMethods: ReadonlySet<string> = new Set(['session', '$session']);
const sessionCallbacks: ReadonlySet<string> = new Set(['withTransaction']);
const noMethods: ReadonlySet<string> = new Set();

function knexTransaction(call: CallExpression, checker: CheckerAdapter): SessionCheckout | undefined {
  if (!startsUnmanagedTransaction(call) || !declaredIn(call, checker, knexPackages)) return;
  return {
    ...transactionMessage,
    what: 'an unmanaged Knex transaction',
    borrows: borrowing(
      (reference) =>
        queriesThrough(reference) || passedAsOption(reference, noOptions, knexMethods, checker, knexPackages),
    ),
  };
}

function sequelizeTransaction(call: CallExpression, checker: CheckerAdapter): SessionCheckout | undefined {
  if (!startsUnmanagedTransaction(call) || !declaredIn(call, checker, sequelizePackages)) return;
  return {
    ...transactionMessage,
    what: 'an unmanaged Sequelize transaction',
    borrows: borrowing((reference) =>
      passedAsOption(reference, sequelizeOptions, noMethods, checker, sequelizePackages),
    ),
  };
}

function transactionExecution(call: Node): CallExpression | undefined {
  if (!ts.isCallExpression(call) || !transactionEnd.has(calleeName(call) ?? '')) return;
  const execute = outerReference(call).parent;
  if (!ts.isPropertyAccessExpression(execute) || execute.name.text !== 'execute') return;
  if (ts.isCallExpression(execute.parent) && execute.parent.expression === execute) return execute.parent;
}

// Kysely's `trx.commit()` and `trx.rollback()` only build the statement; without `.execute()` nothing ends the
// transaction, so such a call is an ordinary use rather than a release.
function unexecutedEnd(reference: Identifier): boolean {
  const access = outerReference(reference).parent;
  if (!ts.isPropertyAccessExpression(access) || !transactionEnd.has(access.name.text)) return false;
  const call = access.parent;
  if (!ts.isCallExpression(call) || call.expression !== access) return false;
  return !transactionExecution(call);
}

// `await db.startTransaction().execute()` is a Kysely controlled transaction.
function kyselyTransaction(call: CallExpression, checker: CheckerAdapter): SessionCheckout | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'execute' || call.arguments.length) return;
  let start = ts.skipOuterExpressions(callee.expression);
  while (
    ts.isCallExpression(start) &&
    ts.isPropertyAccessExpression(start.expression) &&
    ['setIsolationLevel', 'setAccessMode'].includes(start.expression.name.text) &&
    start.arguments.length === 1
  ) {
    start = ts.skipOuterExpressions(start.expression.expression);
  }
  if (!ts.isCallExpression(start) || calleeName(start) !== 'startTransaction' || start.arguments.length) return;
  if (!declaredIn(start, checker, ['kysely'])) return;
  return {
    ...transactionMessage,
    what: 'a Kysely controlled transaction',
    remedy: 'Run `commit().execute()` on success and `rollback().execute()` in a catch or finally block.',
    borrows: unexecutedEnd,
  };
}

function reservedConnection(call: CallExpression, checker: CheckerAdapter): SessionCheckout | undefined {
  if (calleeName(call) !== 'reserve' || call.arguments.length || !declaredIn(call, checker, ['postgres'])) return;
  return {
    releaseMethods: new Set(['release']),
    what: 'a postgres.js reserved connection',
    consequence: 'the connection never returns to the pool and the pool can run out of connections',
    remedy: 'Call `release()` in a finally block, or declare it with `using`.',
    bypassRemedy: 'Cover the whole reservation with a finally block.',
    borrows: borrowing(queriesThrough),
  };
}

function mongoSession(call: CallExpression, checker: CheckerAdapter): SessionCheckout | undefined {
  if (calleeName(call) !== 'startSession' || !declaredIn(call, checker, mongoPackages)) return;
  return {
    releaseMethods: new Set(['endSession']),
    what: 'a MongoDB session',
    consequence: 'the server session stays open, holding any open transaction until it times out',
    remedy: 'Call `endSession()` in a finally block.',
    bypassRemedy: 'Call `endSession()` in a finally block that covers the whole session.',
    borrows: borrowing(
      (reference) => passedAsOption(reference, sessionOptions, sessionMethods, checker, mongoPackages),
      sessionCallbacks,
    ),
  };
}

// The connection-holding object a local is initialized with, or undefined when it is something else. Only a MongoDB
// session is started synchronously; the others are awaited.
function sessionCheckout(initializer: Expression, checker: CheckerAdapter): SessionCheckout | undefined {
  const call = checkoutCall(initializer);
  if (!call) return;
  const method = calleeName(call);
  if (method === 'startSession') return mongoSession(call, checker);
  if (!ts.isAwaitExpression(initializer)) return;
  if (method === 'transaction') return knexTransaction(call, checker) ?? sequelizeTransaction(call, checker);
  if (method === 'reserve') return reservedConnection(call, checker);
  if (method === 'execute') return kyselyTransaction(call, checker);
}

const callbackPools = ['mysql2', 'mysql', '@types/mysql'];
const callbackReleases: ReadonlySet<string> = new Set(['release', 'destroy']);

function releasesOrTransfers(reference: Identifier): boolean {
  const outer = outermostExpression(reference);
  const access = outer.parent;
  if (inspectsOnly(outer) || ts.isVoidExpression(access)) return false;
  if (
    ts.isBinaryExpression(access) &&
    access.left === outer &&
    access.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken
  )
    return false;
  if (!isAccess(access) || access.expression !== outer) return true;
  const method = outermostExpression(access);
  const call = method.parent;
  const name = staticMemberName(access);
  return ts.isCallExpression(call) && call.expression === method && (name === undefined || callbackReleases.has(name));
}

// Whether the callback gives the connection back or passes it on. A release anywhere counts, even in a nested query
// callback. Reading a property or checking for a missing connection keeps ownership here.
function connectionKept(connection: Identifier, body: Node, checker: CheckerAdapter): boolean {
  const symbol = checker.getSymbolAtLocation(connection);
  let kept = false;
  walkNodes(body, (node) => {
    if (kept || !ts.isIdentifier(node) || node.text !== connection.text) return kept;
    const referenced = ts.isShorthandPropertyAssignment(node.parent)
      ? checker.getShorthandAssignmentValueSymbol(node.parent)
      : checker.getSymbolAtLocation(node);
    if (!symbol || referenced !== symbol) return;
    kept = releasesOrTransfers(node);
    return kept;
  });
  return kept;
}

// The connection parameter of a `getConnection((error, connection) => ...)` callback and the body it is used in.
function checkedOutConnection(call: CallExpression): { connection: Identifier; body: Node } | undefined {
  const callback = call.arguments.at(-1);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return;
  const connection = callback.parameters[1]?.name;
  return connection && ts.isIdentifier(connection) ? { connection, body: callback.body } : undefined;
}

// `pool.getConnection((error, connection) => { ... })` from mysql2 or mysql, where the callback never releases the
// connection or passes it on.
function checkCallbackCheckouts(
  sourceFile: SourceFile,
  file: string,
  checker: CheckerAdapter,
  findings: Finding[],
): void {
  if (!sourceFile.text.includes('getConnection')) return;
  walkNodes(sourceFile, (node) => {
    if (!ts.isCallExpression(node) || calleeName(node) !== 'getConnection') return;
    const checkout = checkedOutConnection(node);
    if (!checkout || !declaredIn(node, checker, callbackPools)) return;
    const { connection, body } = checkout;
    if (connectionKept(connection, body, checker)) return;
    const name = connection.text;
    findings.push(
      findingAt(
        sourceFile,
        file,
        connection,
        'db-pool-client-not-released',
        `\`${name}\` is a checked-out database connection and \`${name}.release()\` is never called, so the checkout stays occupied and the pool can run out of connections. Release it when the work ends, on error paths too.`,
      ),
    );
  });
}

export { checkCallbackCheckouts, declaredIn, sessionCheckout, transactionExecution };
