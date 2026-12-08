// mysql-last-insert-id-on-pool: `SELECT LAST_INSERT_ID()` right after an INSERT on a mysql2 pool, a
// Knex instance or a Kysely instance. LAST_INSERT_ID() is per connection and each pool query may check
// out a different one, so the lookup can return another request's ID. Transactions, checked-out
// connections and handles received as parameters can hold one connection, so they are left alone.
import { ts } from '../engine/compiler.js';
import { declaredInPackage, resolvedSymbol, stringValue } from '../schema/ts-helpers.js';
import { constInitializer } from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, Node, Statement } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';

const RULE = 'mysql-last-insert-id-on-pool';
const idQuery = /^\s*select\s+last_insert_id\s*\(\s*\)(?:\s+(?:as\s+)?[`'"]?\w+[`'"]?)?\s*;?\s*$/i;
const insertText = /^\s*insert\s/i;
const mysql2Queries = new Set(['query', 'execute']);
const kyselyExecutes = new Set(['execute', 'executeTakeFirst', 'executeTakeFirstOrThrow']);

interface PoolLibrary {
  readonly packages: readonly string[];
  readonly typeNames: readonly string[];
  readonly insertsOn: (expression: Expression, receiverText: string) => boolean;
  readonly hint: string;
}

function queryText(node: Node | undefined): string | undefined {
  const value = node && ts.skipOuterExpressions(node);
  if (value && ts.isTemplateExpression(value)) return value.head.text;
  return stringValue(value);
}

// The method names along `receiver(...).a(...).b(...)` down to the receiver, or undefined when the
// chain does not start at it.
function chainMethods(expression: Expression, receiverText: string): string[] | undefined {
  const methods: string[] = [];
  let current: Expression = ts.skipOuterExpressions(expression);
  for (;;) {
    if (current.getText() === receiverText) return methods;
    if (ts.isCallExpression(current)) current = current.expression;
    else if (ts.isPropertyAccessExpression(current)) {
      methods.push(current.name.text);
      current = current.expression;
    } else return;
  }
}

function mysql2Insert(expression: Expression, receiverText: string): boolean {
  const call = ts.skipOuterExpressions(expression);
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return false;
  const { name, expression: receiver } = call.expression;
  return (
    mysql2Queries.has(name.text) &&
    receiver.getText() === receiverText &&
    insertText.test(queryText(call.arguments[0]) ?? '')
  );
}

const libraries: Readonly<Record<'mysql2' | 'knex' | 'kysely', PoolLibrary>> = {
  mysql2: {
    packages: ['mysql2'],
    typeNames: ['Pool', 'PoolNamespace'],
    insertsOn: mysql2Insert,
    hint: 'read `insertId` from the INSERT result (`const [result] = await pool.query(...)`)',
  },
  knex: {
    packages: ['knex'],
    typeNames: ['Knex'],
    insertsOn: (expression, receiverText) => {
      const methods = chainMethods(expression, receiverText);
      if (!methods) return false;
      if (methods.includes('insert')) return true;
      const call = ts.skipOuterExpressions(expression);
      return (
        methods.length === 1 &&
        methods[0] === 'raw' &&
        ts.isCallExpression(call) &&
        insertText.test(queryText(call.arguments[0]) ?? '')
      );
    },
    hint: 'on MySQL, Knex `insert()` already resolves to the new ID (`const [id] = await knex(table).insert(row)`)',
  },
  kysely: {
    packages: ['kysely'],
    typeNames: ['Kysely'],
    insertsOn: (expression, receiverText) => {
      const methods = chainMethods(expression, receiverText);
      return Boolean(methods?.includes('insertInto') && kyselyExecutes.has(methods[0]));
    },
    hint: 'read `insertId` from `executeTakeFirst()` on the insert',
  },
};

// The ID lookup's receiver and library: `pool.query(text)`, `knex.raw(text)` or
// sql`text`.execute(db).
function idLookup(call: CallExpression, context: PerformanceRuleContext) {
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee) || call.arguments.length < 1) return;
  const target = ts.skipOuterExpressions(callee.expression);
  if (ts.isTaggedTemplateExpression(target)) {
    if (callee.name.text !== 'execute' || !idQuery.test(stringValue(target.template) ?? '')) return;
    const tag = target.tag;
    const fromKysely =
      resolvedSymbol(tag, context.checker)?.name === 'sql' && declaredInPackage(tag, context.checker, ['kysely']);
    return fromKysely ? { receiver: call.arguments[0], library: libraries.kysely } : undefined;
  }
  if (!idQuery.test(queryText(call.arguments[0]) ?? '')) return;
  if (callee.name.text === 'raw') return { receiver: target, library: libraries.knex };
  if (mysql2Queries.has(callee.name.text)) return { receiver: target, library: libraries.mysql2 };
}

function awaitedOf(statement: Statement | undefined): Expression | undefined {
  let expression: Expression | undefined;
  if (statement && ts.isExpressionStatement(statement)) expression = statement.expression;
  else if (statement && ts.isVariableStatement(statement) && statement.declarationList.declarations.length === 1) {
    expression = statement.declarationList.declarations[0].initializer;
  }
  const awaited = expression && ts.skipOuterExpressions(expression);
  return awaited && ts.isAwaitExpression(awaited) ? awaited.expression : undefined;
}

// The statement whose whole value is `await call`.
function statementAwaiting(call: CallExpression): Statement | undefined {
  const awaited = call.parent;
  if (!ts.isAwaitExpression(awaited)) return;
  const holder = ts.isVariableDeclaration(awaited.parent) ? awaited.parent.parent.parent : awaited.parent;
  if (!ts.isExpressionStatement(holder) && !ts.isVariableStatement(holder)) return;
  return awaitedOf(holder) === call ? holder : undefined;
}

// A parameter can hold one connection even when typed as the pool: a callback handle
// (`db.connection().execute(async (db) => ...)`) or a transaction passed to a helper typed `Knex` or
// `Kysely`, which their transactions extend.
function isParameter(receiver: Expression, checker: CheckerAdapter): boolean {
  let current: Expression | undefined = receiver;
  const seen = new Set<Node>();
  while (current && ts.isIdentifier(current) && !seen.has(current)) {
    seen.add(current);
    const declaration = resolvedSymbol(current, checker)?.valueDeclaration;
    if (declaration && ts.isParameter(declaration)) return true;
    current = constInitializer(current, checker);
  }
  return false;
}

function isCallbackType(type: TypeAdapter): boolean {
  if (type.isUnion()) return type.types?.some(isCallbackType) ?? false;
  return type.getCallSignatures().length > 0;
}

function isConstBinding(binding: Node): boolean {
  let declaration = binding;
  while (ts.isBindingElement(declaration)) declaration = declaration.parent.parent;
  return ts.isVariableDeclaration(declaration) && Boolean(declaration.parent.flags & ts.NodeFlags.Const);
}

// A callback overload binds execution to the INSERT's completion, but using the pool again
// still doesn't bind the lookup to that INSERT's connection.
function insideMysqlInsertCallback(call: CallExpression, receiver: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(receiver)) return false;
  const callback = ts.findAncestor(call.parent, ts.isFunctionLike);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return false;
  let argument: Node = callback;
  while (ts.isOuterExpression(argument.parent)) argument = argument.parent;
  const insert = argument.parent;
  if (!ts.isCallExpression(insert) || insert.arguments.at(-1) !== argument) return false;
  if (!ts.isPropertyAccessExpression(insert.expression) || !mysql2Insert(insert, receiver.text)) return false;
  const binding = resolvedSymbol(receiver, checker)?.valueDeclaration;
  if (!binding || !isConstBinding(binding)) return false;
  if (resolvedSymbol(insert.expression.expression, checker)?.valueDeclaration !== binding) return false;
  const overload = checker.getResolvedSignature(insert)?.declaration;
  if (!overload || (!ts.isMethodSignature(overload) && !ts.isMethodDeclaration(overload))) return false;
  const callbackType = overload.parameters[insert.arguments.length - 1]?.type;
  return callbackType !== undefined && isCallbackType(checker.getTypeAtLocation(callbackType));
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const lookup = idLookup(call, context);
  if (!lookup || !ts.isPropertyAccessExpression(call.expression)) return;
  const { receiver, library } = lookup;
  const handle = ts.skipOuterExpressions(receiver);
  if (!context.isPackageType(receiver, library.packages, library.typeNames) || isParameter(handle, context.checker))
    return;
  const callback = library === libraries.mysql2 && insideMysqlInsertCallback(call, handle, context.checker);
  if (!callback) {
    const statement = statementAwaiting(call);
    if (!statement || !ts.isBlock(statement.parent)) return;
    const siblings = statement.parent.statements;
    const previous = awaitedOf(siblings[siblings.indexOf(statement) - 1]);
    if (!previous || !library.insertsOn(previous, handle.getText())) return;
  }
  const hint = callback ? 'read `insertId` from the INSERT callback result' : library.hint;
  context.report(
    call.expression.name,
    RULE,
    `SELECT LAST_INSERT_ID() is per connection, and this pool can run it on a different connection than the INSERT before it, returning another insert's ID. Instead, ${hint}.`,
  );
}

export { check };
