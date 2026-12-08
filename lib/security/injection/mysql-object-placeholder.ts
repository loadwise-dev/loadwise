// `mysql-object-placeholder-injection`: request data that can arrive as an object bound to a `?`
// placeholder in `mysql` or `mysql2` `query()`. Their escaping expands an object into
// `` `key` = 'value' `` pairs, so `WHERE password = ?` given `{ "password": 1 }` compares a column
// with itself and matches every row.
import { ts } from '../../performance/engine/compiler.js';
import { bindingUses, mayWriteLimit, orderBeforeRequest } from '../../performance/request/http-options-writes.js';
import { outsideWrappers } from '../../performance/query-loops/query-results.js';
import { effectiveProperty, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { reportTraced, methodName, createdBy, initializerOf, localLiteral } from './shared.js';
import { referencesOf } from '../auth-crypto/shared.js';
import { objectValueTrace, valueLeaves, wholeObjectTrace } from './nosql.js';
import type {
  ArrayLiteralExpression,
  CallExpression,
  Expression,
  NewExpression,
  Node,
  ObjectLiteralExpression,
} from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'mysql-object-placeholder-injection';
const placeholderPattern = /\?\??/g;
const valuePlaceholder = '?';
const listMutators = new Set(['copyWithin', 'fill', 'pop', 'push', 'reverse', 'shift', 'sort', 'splice', 'unshift']);
// `SET ?` takes an object of columns on purpose; whether its keys are allowed is `mass-assignment`.
const objectPlaceholderContext = /\bSET\s*$/i;
// The driver fills placeholders inside quotes and comments too, so comments are only skipped when
// reading whether a placeholder follows `SET`.
const sqlComment = /\/\*[\s\S]*?\*\/|(?:--|#)[^\n]*/g;

function message(label: string) {
  return `\`${label}\` is bound to a \`?\` placeholder and can be an object such as \`{ "password": 1 }\`, which the MySQL client expands into a \`password = 1\` comparison that changes what the query matches. Pass \`String(value)\`, or validate the body with a schema.`;
}

function isMysqlModule(module: string | undefined) {
  return module === 'mysql' || module === 'mysql2' || !!module?.startsWith('mysql2/');
}

function propertyValue(
  literal: ObjectLiteralExpression,
  name: string,
  options?: Parameters<typeof effectiveProperty>[2],
): Expression | undefined {
  const property = effectiveProperty(literal, name, options);
  if (!property || property === 'unknown') return;
  if (ts.isPropertyAssignment(property)) return property.initializer;
  if (ts.isShorthandPropertyAssignment(property)) return property.name;
}

function isMysqlFactory(created: CallExpression | NewExpression, context: SecurityRuleContext) {
  return ts.isCallExpression(created) && isMysqlModule(context.libraryCall(created)?.module);
}

// `createConnection({ stringifyObjects: true })` turns an object into a string instead of pairs. A
// spread after the flag or a later write to it can turn it off again, so neither is trusted.
function stringifiesObjects(created: CallExpression | NewExpression, context: SecurityRuleContext) {
  if (!isMysqlFactory(created, context)) return false;
  const argument = created.arguments?.[0];
  const options = argument && localLiteral(argument, context);
  const key = 'stringifyObjects';
  const flag = options && propertyValue(options, key);
  if (!options || !flag || flag.kind !== ts.SyntaxKind.TrueKeyword) return false;
  const named = ts.skipOuterExpressions(argument);
  return !ts.isIdentifier(named) || !mayWriteLimit(options, named, [key], [key], context.checker);
}

// `execute()` sends a prepared statement, which binds an object as one value, so only `query()`
// expands objects.
function isMysqlQuery(call: CallExpression, context: SecurityRuleContext) {
  if (methodName(call) !== 'query') return false;
  const callee = ts.skipOuterExpressions(call.expression);
  const receiver = ts.isPropertyAccessExpression(callee) ? callee.expression : undefined;
  const recognised =
    isMysqlModule(context.libraryCall(call)?.module) ||
    createdBy(receiver, (created) => isMysqlFactory(created, context), context.checker);
  return recognised && !createdBy(receiver, (created) => stringifiesObjects(created, context), context.checker);
}

// The text of a literal, or of a `const` that holds one.
function literalText(node: Expression | undefined, context: SecurityRuleContext): string | undefined {
  const value = node && ts.skipOuterExpressions(node);
  if (!value) return;
  if (ts.isStringLiteralLike(value)) return value.text;
  const initializer = ts.isIdentifier(value) ? initializerOf(value, context.checker) : undefined;
  const local = initializer && ts.skipOuterExpressions(initializer);
  return local && ts.isStringLiteralLike(local) ? local.text : undefined;
}

function isCallback(node: Expression, context: SecurityRuleContext) {
  const value = ts.skipOuterExpressions(node);
  if (ts.isArrowFunction(value) || ts.isFunctionExpression(value)) return true;
  return context.checker.getTypeAtLocation(value).getCallSignatures().length > 0;
}

function localDeclaration(value: Expression, context: SecurityRuleContext) {
  if (!ts.isIdentifier(value)) return;
  const symbol = ts.isShorthandPropertyAssignment(value.parent)
    ? context.checker.getShorthandAssignmentValueSymbol(value.parent)
    : context.checker.getSymbolAtLocation(value);
  const declaration = symbol?.valueDeclaration;
  return declaration && ts.isVariableDeclaration(declaration) ? declaration : undefined;
}

function stableSpread(value: Expression, context: SecurityRuleContext): ObjectLiteralExpression | undefined {
  const literal = localLiteral(value, context);
  const declaration = literal && localDeclaration(value, context);
  if (!literal || !declaration || !ts.isIdentifier(declaration.name)) return;
  const precedesSpread = orderBeforeRequest(literal, value);
  const reads = referencesOf(declaration.name, declaration.getSourceFile(), context.checker);
  if (reads.some((use) => use !== value && precedesSpread(use))) return;
  return literal;
}

function selectedValues(use: Node, property: string | undefined): Node | undefined {
  if (!property) return use;
  const access = use.parent;
  if ((!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) || access.expression !== use)
    return;
  const name = staticMemberName(access);
  if (name === undefined || name === property) return outsideWrappers(access);
}

function mayChangeList(use: Node): boolean {
  const parent = use.parent;
  if ((ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) && parent.expression === use) {
    const target = outsideWrappers(parent);
    if (ts.isAssignmentTarget(target) || ts.isDeleteExpression(target.parent)) return true;
    const name = staticMemberName(parent);
    return (
      ts.isCallExpression(target.parent) &&
      target.parent.expression === target &&
      (name === undefined || listMutators.has(name))
    );
  }
  return (
    ts.isAssignmentTarget(use) ||
    ts.isVariableDeclaration(parent) ||
    ts.isPropertyAssignment(parent) ||
    (ts.isCallExpression(parent) && parent.expression !== use)
  );
}

function listMayChange(
  value: Expression | undefined,
  call: CallExpression,
  context: SecurityRuleContext,
  property?: string,
): boolean {
  if (!value) return false;
  const reference = ts.skipOuterExpressions(value);
  const declaration = localDeclaration(reference, context);
  const initializer = declaration?.initializer && ts.skipOuterExpressions(declaration.initializer);
  if (!declaration || !initializer) return false;
  if (!property && !ts.isArrayLiteralExpression(initializer)) return false;
  const precedesCall = orderBeforeRequest(initializer, call);
  return bindingUses(declaration, context.checker).some((use) => {
    if (use === reference || !precedesCall(use)) return false;
    const selected = selectedValues(outsideWrappers(use), property);
    return selected !== undefined && mayChangeList(selected);
  });
}

// `query(sql, values)`, `query({ sql, values })`, or `query({ sql }, values)`, where the positional
// values replace `options.values` unless the second argument is the callback. The SQL text and the
// options may be held in local `const`s.
function sqlAndValues(call: CallExpression, context: SecurityRuleContext) {
  const [first, second] = call.arguments;
  const options = first && localLiteral(first, context);
  if (!options) {
    return {
      sql: literalText(first, context),
      values: listMayChange(second, call, context) ? undefined : second,
    };
  }
  const positional = second && !isCallback(second, context) ? second : undefined;
  const reference = ts.skipOuterExpressions(first);
  const keys = positional ? ['sql'] : ['sql', 'values'];
  if (ts.isIdentifier(reference) && mayWriteLimit(options, reference, keys, keys, context.checker))
    return { sql: undefined, values: undefined };
  const spreadOptions = {
    guardSpreadGetters: true,
    resolveSpread: (value: Expression) => stableSpread(value, context),
  };
  const values = positional ?? propertyValue(options, 'values', spreadOptions);
  const changed =
    listMayChange(values, call, context) || (!positional && listMayChange(first, call, context, 'values'));
  return {
    sql: literalText(propertyValue(options, 'sql', spreadOptions), context),
    values: changed ? undefined : values,
  };
}

// The array literal the values are, or that a local `const` holds.
function boundList(values: Expression, context: SecurityRuleContext): ArrayLiteralExpression | undefined {
  const value = ts.skipOuterExpressions(values);
  if (ts.isArrayLiteralExpression(value)) return value;
  const initializer = ts.isIdentifier(value) ? initializerOf(value, context.checker) : undefined;
  const local = initializer && ts.skipOuterExpressions(initializer);
  return local && ts.isArrayLiteralExpression(local) ? local : undefined;
}

// The element bound to each of `placeholderCount` placeholders. The elements before a spread fill
// the first placeholders; with a single spread, the elements after it fill the last ones.
function listBindings(list: ArrayLiteralExpression, placeholderCount: number): (Expression | undefined)[] {
  const bound: (Expression | undefined)[] = Array.from({ length: placeholderCount });
  const spreadIndexes = list.elements.flatMap((element, index) => (ts.isSpreadElement(element) ? [index] : []));
  const head = spreadIndexes.length ? list.elements.slice(0, spreadIndexes[0]) : list.elements;
  head.forEach((element, index) => (bound[index] = element));
  if (spreadIndexes.length !== 1) return bound;
  const tail = list.elements.slice(spreadIndexes[0] + 1);
  tail.forEach((element, index) => {
    const position = placeholderCount - tail.length + index;
    if (position >= head.length) bound[position] = element;
  });
  return bound;
}

// The values bound to each placeholder, in order. A single non-array value fills the only
// placeholder.
function boundValues(values: Expression, placeholderCount: number, context: SecurityRuleContext) {
  const list = boundList(values, context);
  if (!list) return placeholderCount === 1 ? [values] : [];
  return listBindings(list, placeholderCount);
}

// An object built here is a value the code chose, unless request keys are spread into it.
function reportBuiltObject(value: Expression, built: ObjectLiteralExpression, context: SecurityRuleContext) {
  for (const property of built.properties) {
    const trace = ts.isSpreadAssignment(property) ? wholeObjectTrace(property.expression, context) : undefined;
    if (trace) return reportTraced(context, value, ruleId, message(trace.label), trace);
  }
}

function reportBound(value: Expression, context: SecurityRuleContext) {
  for (const leaf of valueLeaves(value, context.checker)) {
    if (ts.isObjectLiteralExpression(leaf)) return reportBuiltObject(value, leaf, context);
    // An array built here is a value the code chose.
    if (ts.isArrayLiteralExpression(leaf)) continue;
    const trace = objectValueTrace(leaf, context);
    if (trace) return reportTraced(context, value, ruleId, message(trace.label), trace);
  }
}

// `query('… = ? AND … = ?', req.body.values)`: the request supplies every bound value.
function reportRequestList(values: Expression, context: SecurityRuleContext) {
  if (boundList(values, context)) return;
  const trace = objectValueTrace(values, context);
  if (trace) reportTraced(context, values, ruleId, message(trace.label), trace);
}

function check(call: CallExpression, context: SecurityRuleContext) {
  if (!call.arguments.length || !isMysqlQuery(call, context)) return;
  const { sql, values } = sqlAndValues(call, context);
  if (sql === undefined || !values) return;
  const placeholders = [...sql.matchAll(placeholderPattern)];
  const comparisons = placeholders.flatMap((placeholder, index) =>
    placeholder[0] === valuePlaceholder &&
    !objectPlaceholderContext.test(sql.slice(0, placeholder.index).replaceAll(sqlComment, ''))
      ? [index]
      : [],
  );
  if (placeholders.length > 1 && comparisons.length) reportRequestList(values, context);
  const bound = boundValues(values, placeholders.length, context);
  for (const index of comparisons) {
    const value = bound[index];
    if (value) reportBound(value, context);
  }
}

export { check, sqlAndValues, boundList, listBindings };
