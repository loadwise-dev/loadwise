// mysql-last-insert-id-on-pool: `SELECT LAST_INSERT_ID()` right after an INSERT on a mysql2 pool, a
// Knex instance or a Kysely instance. LAST_INSERT_ID() is per connection and each pool query may check
// out a different one, so the lookup can return another request's ID. Transactions, checked-out
// connections and handles received as parameters can hold one connection, so they are left alone.
import { ts } from '../engine/compiler.js';
import { identifiersByName, valueSymbol } from '../request/phase5-ast.js';
import { declaredInPackage, resolvedSymbol, stringValue } from '../schema/ts-helpers.js';
import {
  constInitializer,
  effectiveProperty,
  immediateInvocation,
  outermostExpression,
} from '../../shared/analysis/ast-semantics.js';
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
  readonly insertsOn: (expression: Expression, receiverText: string, checker: CheckerAdapter) => boolean;
  readonly hint: string;
}

function queryText(node: Node | undefined): string | undefined {
  const value = node && ts.skipOuterExpressions(node);
  if (value && ts.isTemplateExpression(value)) return value.head.text;
  return stringValue(value);
}

function mysql2InsertText(argument: Expression | undefined, checker: CheckerAdapter): string | undefined {
  const value = constSqlExpression(argument, checker);
  if (!value || !ts.isObjectLiteralExpression(value)) return queryText(value);
  const property = effectiveProperty(value, 'sql', { guardSpreadGetters: true });
  if (property && property !== 'unknown' && ts.isPropertyAssignment(property)) {
    return queryText(constSqlExpression(property.initializer, checker));
  }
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

function constSqlExpression(expression: Expression | undefined, checker: CheckerAdapter): Expression | undefined {
  let value = expression && ts.skipOuterExpressions(expression);
  const seen = new Set<Node>();
  while (value && ts.isIdentifier(value) && !seen.has(value)) {
    seen.add(value);
    const initializer = constInitializer(value, checker);
    if (!initializer) break;
    value = initializer;
  }
  return value;
}

function mysql2Insert(expression: Expression, receiverText: string, checker: CheckerAdapter): boolean {
  const call = ts.skipOuterExpressions(expression);
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return false;
  const { name, expression: receiver } = call.expression;
  return (
    mysql2Queries.has(name.text) &&
    receiver.getText() === receiverText &&
    insertText.test(mysql2InsertText(call.arguments[0], checker) ?? '')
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
    if (declaration && ts.isParameter(enclosingBinding(declaration))) return true;
    current = constInitializer(current, checker);
  }
  return false;
}

function isCallbackType(type: TypeAdapter): boolean {
  if (type.isUnion()) return type.types?.some(isCallbackType) ?? false;
  return type.getCallSignatures().length > 0;
}

function enclosingBinding(binding: Node): Node {
  while (ts.isBindingElement(binding)) binding = binding.parent.parent;
  return binding;
}

function mysqlCallbackArgument(callback: Node, checker: CheckerAdapter): Node | undefined {
  const value = outermostExpression(callback);
  if (ts.isCallExpression(value.parent)) return value;
  const declaration = ts.isFunctionDeclaration(callback) ? callback : value.parent;
  if (ts.isVariableDeclaration(declaration)) {
    if (declaration.initializer !== value || !(declaration.parent.flags & ts.NodeFlags.Const)) return;
  } else if (!ts.isFunctionDeclaration(declaration)) return;
  const name = declaration.name;
  if (!name || !ts.isIdentifier(name) || ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export) return;
  const symbol = valueSymbol(name, checker);
  if (!symbol) return;
  const references = identifiersByName(name.getSourceFile())
    .get(name.text)
    ?.filter((reference) => reference !== name && valueSymbol(reference, checker) === symbol);
  if (references?.length === 1 && !ts.findAncestor(references[0], (ancestor) => ancestor === callback))
    return outermostExpression(references[0]);
}

function mysqlCallbackQuery(callback: Node, binding: Node, checker: CheckerAdapter): CallExpression | undefined {
  const argument = mysqlCallbackArgument(callback, checker);
  if (!argument) return;
  const query = argument.parent;
  if (!ts.isCallExpression(query) || query.arguments.at(-1) !== argument) return;
  const callee = query.expression;
  if (!ts.isPropertyAccessExpression(callee) || !mysql2Queries.has(callee.name.text)) return;
  if (resolvedSymbol(callee.expression, checker)?.valueDeclaration !== binding) return;
  const overload = checker.getResolvedSignature(query)?.declaration;
  if (
    !overload ||
    (!ts.isMethodSignature(overload) && !ts.isMethodDeclaration(overload) && !ts.isCallSignatureDeclaration(overload))
  )
    return;
  const callbackType = overload.parameters[query.arguments.length - 1]?.type;
  if (callbackType && isCallbackType(checker.getTypeAtLocation(callbackType))) return query;
}

function enclosingExecutedFunction(location: Node): Node | undefined {
  for (let child = location, parent = child.parent; parent; child = parent, parent = child.parent) {
    if (ts.isFunctionLike(parent)) return parent;
    if (
      ts.isPropertyDeclaration(parent) &&
      parent.initializer === child &&
      !(ts.getCombinedModifierFlags(parent) & ts.ModifierFlags.Static) &&
      !immediateInvocation(parent.parent)
    )
      return;
  }
}

// Cross only immediately invoked functions or proven callbacks on the same pool. An ordinary
// nested function or a callback passed to opaque code might never run.
function insideMysqlInsertCallback(call: CallExpression, receiver: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(receiver)) return false;
  const binding = resolvedSymbol(receiver, checker)?.valueDeclaration;
  if (!binding) return false;
  const declaration = enclosingBinding(binding);
  if (!ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const)) return false;

  let current: Node = call;
  const visited = new Set<Node>();
  for (;;) {
    const callback = enclosingExecutedFunction(current);
    if (
      !callback ||
      (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback) && !ts.isFunctionDeclaration(callback)) ||
      callback.asteriskToken ||
      visited.has(callback)
    )
      return false;
    visited.add(callback);
    const invoked = immediateInvocation(callback);
    if (invoked) {
      current = invoked;
      continue;
    }
    const query = mysqlCallbackQuery(callback, binding, checker);
    if (!query) return false;
    if (mysql2Insert(query, receiver.text, checker)) return true;
    current = query;
  }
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
    if (!previous || !library.insertsOn(previous, handle.getText(), context.checker)) return;
  }
  const hint = callback ? 'read `insertId` from the INSERT callback result' : library.hint;
  context.report(
    call.expression.name,
    RULE,
    `SELECT LAST_INSERT_ID() is per connection, and this pool can run it on a different connection than the INSERT before it, returning another insert's ID. Instead, ${hint}.`,
  );
}

export { check };
