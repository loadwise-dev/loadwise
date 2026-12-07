// `mysql-object-placeholder-injection`: request data that can arrive as an object bound to a `?`
// placeholder in `mysql` or `mysql2` `query()`. Their escaping expands an object into
// `` `key` = 'value' `` pairs, so `WHERE password = ?` given `{ "password": 1 }` compares a column
// with itself and matches every row.
import { ts } from '../../performance/engine/compiler.js';
import { reportTraced, methodName, createdBy, initializerOf } from './shared.js';
import { objectValueTrace, valueLeaves } from './nosql.js';
import { localLiteral } from './prisma-operators.js';
import type { CallExpression, Expression, NewExpression, ObjectLiteralExpression } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'mysql-object-placeholder-injection';
const placeholderPattern = /\?\??/g;
const valuePlaceholder = '?';
// `SET ?` takes an object of columns on purpose; whether its keys are allowed is `mass-assignment`.
const objectPlaceholderContext = /\bSET\s*$/i;
const blockComment = /\/\*[\s\S]*?\*\//g;

function message(label: string) {
  return `\`${label}\` is bound to a \`?\` placeholder and can be an object such as \`{ "password": 1 }\`, which the MySQL client expands into a \`password = 1\` comparison that changes what the query matches. Pass \`String(value)\`, or validate the body with a schema.`;
}

function isMysqlModule(module: string | undefined) {
  return module === 'mysql' || module === 'mysql2' || !!module?.startsWith('mysql2/');
}

function propertyValue(literal: ObjectLiteralExpression, name: string): Expression | undefined {
  for (const property of literal.properties) {
    const named =
      ts.isPropertyAssignment(property) &&
      (ts.isIdentifier(property.name) || ts.isStringLiteralLike(property.name)) &&
      property.name.text === name;
    if (named) return property.initializer;
    if (ts.isShorthandPropertyAssignment(property) && property.name.text === name) return property.name;
  }
}

function isMysqlFactory(created: CallExpression | NewExpression, context: SecurityRuleContext) {
  return ts.isCallExpression(created) && isMysqlModule(context.libraryCall(created)?.module);
}

// `createConnection({ stringifyObjects: true })` turns an object into a string instead of pairs.
function stringifiesObjects(created: CallExpression | NewExpression, context: SecurityRuleContext) {
  if (!isMysqlFactory(created, context)) return false;
  const options = created.arguments?.[0] && localLiteral(created.arguments[0], context);
  const flag = options && propertyValue(options, 'stringifyObjects');
  return !!flag && flag.kind === ts.SyntaxKind.TrueKeyword;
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

// `query(sql, values)`, `query({ sql, values })`, or `query({ sql }, values)`, where the positional
// values replace `options.values` unless the second argument is the callback.
function sqlAndValues(call: CallExpression, context: SecurityRuleContext) {
  const [first, second] = call.arguments;
  const options = first && ts.skipOuterExpressions(first);
  if (!options || !ts.isObjectLiteralExpression(options)) return { sql: literalText(first, context), values: second };
  const positional = second && !isCallback(second, context) ? second : undefined;
  return {
    sql: literalText(propertyValue(options, 'sql'), context),
    values: positional ?? propertyValue(options, 'values'),
  };
}

// The values bound to each placeholder, in order. A single non-array value fills the only
// placeholder.
function boundValues(values: Expression, placeholderCount: number, context: SecurityRuleContext) {
  const value = ts.skipOuterExpressions(values);
  const initializer = ts.isIdentifier(value) ? initializerOf(value, context.checker) : undefined;
  const local = initializer && ts.skipOuterExpressions(initializer);
  const list = ts.isArrayLiteralExpression(value)
    ? value
    : local && ts.isArrayLiteralExpression(local)
      ? local
      : undefined;
  if (!list) return placeholderCount === 1 ? [values] : [];
  const spread = list.elements.findIndex((element) => ts.isSpreadElement(element));
  return spread < 0 ? [...list.elements] : list.elements.slice(0, spread);
}

function check(call: CallExpression, context: SecurityRuleContext) {
  if (!call.arguments.length || !isMysqlQuery(call, context)) return;
  const { sql, values } = sqlAndValues(call, context);
  if (sql === undefined || !values) return;
  const placeholders = [...sql.matchAll(placeholderPattern)];
  const bound = boundValues(values, placeholders.length, context);
  placeholders.forEach((placeholder, index) => {
    const value = bound[index];
    if (!value || placeholder[0] !== valuePlaceholder) return;
    if (objectPlaceholderContext.test(sql.slice(0, placeholder.index).replaceAll(blockComment, ''))) return;
    for (const leaf of valueLeaves(value, context.checker)) {
      // An object or array built here is a value the code chose.
      if (ts.isObjectLiteralExpression(leaf) || ts.isArrayLiteralExpression(leaf)) continue;
      const trace = objectValueTrace(leaf, context);
      if (trace) return reportTraced(context, value, ruleId, message(trace.label), trace);
    }
  });
}

export { check };
