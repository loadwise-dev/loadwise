import { ts } from '../../shared/analysis/compiler.js';
import { modulePathOf } from '../analysis/call-syntax.js';
import { isGeneratedPrismaFile } from '../orm/prisma.js';
import { namedFunction } from './transaction-flow.js';
import type { TransactionCallback } from './transaction-flow.js';
import type { CallExpression, Expression, Identifier, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

/** The database library a declaration belongs to, and the connection family its transactions share. */
interface TransactionLibrary {
  name: string;
  family: string;
}

/** A transaction opened with a callback, and the callback that runs inside it. */
interface TransactionOpener {
  library: TransactionLibrary;
  callback: TransactionCallback;
}

// Objection runs its queries on Knex connections, so a Knex transaction binds Objection queries too.
const PACKAGE_LIBRARIES: readonly (readonly [prefix: string, library: TransactionLibrary])[] = [
  ['knex/', { name: 'Knex', family: 'knex' }],
  ['objection/', { name: 'Objection', family: 'knex' }],
  ['drizzle-orm/', { name: 'Drizzle', family: 'drizzle' }],
  ['kysely/', { name: 'Kysely', family: 'kysely' }],
  ['sequelize/', { name: 'Sequelize', family: 'sequelize' }],
  ['sequelize-typescript/', { name: 'Sequelize', family: 'sequelize' }],
  ['mongoose/', { name: 'Mongoose', family: 'mongo' }],
  ['mongodb/', { name: 'MongoDB', family: 'mongo' }],
  ['pg/', { name: 'pg', family: 'pg' }],
  ['@types/pg/', { name: 'pg', family: 'pg' }],
  ['pg-pool/', { name: 'pg', family: 'pg' }],
  ['@types/pg-pool/', { name: 'pg', family: 'pg' }],
  ['mysql2/', { name: 'mysql2', family: 'mysql2' }],
  ['postgres/', { name: 'postgres.js', family: 'postgres' }],
  ['@mikro-orm/', { name: 'MikroORM', family: 'mikro-orm' }],
  ['@prisma/', { name: 'Prisma', family: 'prisma' }],
  ['.prisma/', { name: 'Prisma', family: 'prisma' }],
];
const PRISMA: TransactionLibrary = { name: 'Prisma', family: 'prisma' };
// The method that opens a callback transaction, with the libraries that declare it.
const OPENER_FAMILIES: Readonly<Record<string, readonly string[]>> = {
  transaction: ['knex', 'drizzle', 'sequelize', 'mongo'],
  execute: ['kysely'],
  begin: ['postgres'],
  withTransaction: ['mongo'],
  transactional: ['mikro-orm'],
  $transaction: ['prisma'],
};
// `transaction()` without a callback returns a transaction the caller must commit.
const UNMANAGED_START_FAMILIES = new Set(['knex', 'sequelize']);
const COMMIT_FAMILIES = new Set(['knex', 'sequelize', 'mysql2']);

function resolvedDeclaration(node: Node, checker: CheckerAdapter): Node | undefined {
  return checker.getResolvedSignature(node)?.declaration;
}

function libraryOfDeclaration(declaration: Node | undefined): TransactionLibrary | undefined {
  if (!declaration) return;
  if (isGeneratedPrismaFile(declaration.getSourceFile())) return PRISMA;
  const modulePath = modulePathOf(declaration);
  return modulePath === undefined
    ? undefined
    : PACKAGE_LIBRARIES.find(([prefix]) => modulePath.startsWith(prefix))?.[1];
}

/** The library that declares what a call or tagged template resolves to. */
function libraryOf(node: Node, checker: CheckerAdapter): TransactionLibrary | undefined {
  return libraryOfDeclaration(resolvedDeclaration(node, checker));
}

function methodName(call: CallExpression): string | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isPropertyAccessExpression(callee)) return callee.name.text;
  if (ts.isIdentifier(callee)) return callee.text;
}

// Kysely's `execute` opens a transaction only on the builder that `db.transaction()` returns.
function isKyselyTransactionBuilder(declaration: Node | undefined): boolean {
  const owner = declaration?.parent;
  return !!owner && ts.isClassDeclaration(owner) && owner.name?.text === 'TransactionBuilder';
}

/**
 * A generator function called as a transaction callback returns an unstarted iterator, and the
 * libraries that take a callback await that value instead of iterating it: the body never runs, so
 * its work is not transaction work. Ordinary and async callbacks do run their bodies.
 */
function isGeneratorCallback(callback: TransactionCallback): boolean {
  return (
    (ts.isFunctionDeclaration(callback) || ts.isFunctionExpression(callback)) && callback.asteriskToken !== undefined
  );
}

function callbackOf(argument: Expression, checker: CheckerAdapter): TransactionCallback | undefined {
  const inline = ts.isArrowFunction(argument) || ts.isFunctionExpression(argument) ? argument : undefined;
  const callback = inline ?? namedFunction(argument, checker);
  return callback && !isGeneratorCallback(callback) ? callback : undefined;
}

/**
 * The library and callback of a transaction opened with a callback: Knex, Objection, Drizzle and
 * Sequelize `transaction(cb)`, Kysely `transaction().execute(cb)`, postgres.js `begin(cb)`, Mongoose
 * `connection.transaction(cb)`, `session.withTransaction(cb)`, MikroORM `transactional(cb)` and
 * Prisma `$transaction(cb)`.
 */
function transactionOpener(call: CallExpression, checker: CheckerAdapter): TransactionOpener | undefined {
  const name = methodName(call);
  const families = name === undefined ? undefined : OPENER_FAMILIES[name];
  if (!families) return;
  // An inline callback, or a local function passed by name; a generator body never runs.
  const callback = call.arguments.map((argument) => callbackOf(argument, checker)).find((candidate) => candidate);
  if (!callback) return;
  const declaration = resolvedDeclaration(call, checker);
  const library = libraryOfDeclaration(declaration);
  if (!library || !families.includes(library.family)) return;
  if (name === 'execute' && !isKyselyTransactionBuilder(declaration)) return;
  return { library, callback };
}

/** Whether a call opens one of the library transactions above with a callback. */
function isLibraryTransactionCall(call: CallExpression, checker: CheckerAdapter): boolean {
  return transactionOpener(call, checker) !== undefined;
}

function awaitedClientBinding(call: CallExpression): Identifier | undefined {
  let current: Node = call;
  while (ts.isParenthesizedExpression(current.parent)) current = current.parent;
  const awaited = current.parent;
  if (!ts.isAwaitExpression(awaited)) return;
  const target = awaited.parent;
  if (ts.isVariableDeclaration(target)) return ts.isIdentifier(target.name) ? target.name : undefined;
  if (!ts.isBinaryExpression(target) || target.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  return target.right === awaited && ts.isIdentifier(target.left) ? target.left : undefined;
}

function identifierReceiver(call: CallExpression): Identifier | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const receiver = ts.skipOuterExpressions(callee.expression);
  return ts.isIdentifier(receiver) ? receiver : undefined;
}

/**
 * The client binding of an unmanaged transaction this node starts: `const trx = await
 * knex.transaction()`, `t = await sequelize.transaction()` on a declared `t`, or mysql2
 * `conn.beginTransaction()`.
 */
function libraryTransactionStart(node: Node, checker: CheckerAdapter): Identifier | undefined {
  if (!ts.isCallExpression(node)) return;
  const name = methodName(node);
  if (name !== 'transaction' && name !== 'beginTransaction') return;
  // Knex and Sequelize take transaction options; a function argument makes it a managed transaction.
  if (node.arguments.some((argument) => ts.isFunctionLike(argument))) return;
  if (name === 'beginTransaction' && node.arguments.length) return;
  const family = libraryOf(node, checker)?.family;
  if (name === 'beginTransaction') return family === 'mysql2' ? identifierReceiver(node) : undefined;
  return family && UNMANAGED_START_FAMILIES.has(family) ? awaitedClientBinding(node) : undefined;
}

/** The client binding an unmanaged Knex, Sequelize or mysql2 transaction commits or rolls back on. */
function libraryTransactionEnd(node: Node, checker: CheckerAdapter): Identifier | undefined {
  if (!ts.isCallExpression(node)) return;
  const name = methodName(node);
  if (name !== 'commit' && name !== 'rollback') return;
  const family = libraryOf(node, checker)?.family;
  return family && COMMIT_FAMILIES.has(family) ? identifierReceiver(node) : undefined;
}

// What the first call of a chain is invoked on, as written: `db.insert` and `db` for
// `db.insert(t).values(x)`, `this.knex` and `this` for `this.knex('users').insert(row)`, `sql` for
// a postgres.js tagged template. Two chains on one handle share at least one entry.
function handleTexts(expression: Expression): string[] {
  let innermostCallee: Expression | undefined;
  let current: Expression = ts.skipOuterExpressions(expression);
  for (;;) {
    if (ts.isCallExpression(current)) innermostCallee = ts.skipOuterExpressions(current.expression);
    else if (ts.isTaggedTemplateExpression(current)) innermostCallee = ts.skipOuterExpressions(current.tag);
    else if (!ts.isPropertyAccessExpression(current) && !ts.isElementAccessExpression(current)) break;
    current = ts.skipOuterExpressions(ts.isTaggedTemplateExpression(current) ? current.tag : current.expression);
  }
  if (!innermostCallee) return [];
  const texts = [innermostCallee.getText()];
  if (ts.isPropertyAccessExpression(innermostCallee))
    texts.push(ts.skipOuterExpressions(innermostCallee.expression).getText());
  return texts;
}

export type { TransactionLibrary };
export {
  handleTexts,
  identifierReceiver,
  isLibraryTransactionCall,
  libraryOf,
  libraryTransactionEnd,
  libraryTransactionStart,
  methodName,
  transactionOpener,
};
