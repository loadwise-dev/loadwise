// `prisma-operator-injection`: request data that can arrive as an object used as a field value in a
// Prisma `where`. Prisma reads `{ "not": "" }` or `{ "startsWith": "" }` there as a filter, so a
// lookup by a secret value can match any row.
import { ts } from '../../performance/engine/compiler.js';
import {
  reportTraced,
  methodName,
  createdBy,
  calledExport,
  localLiteral,
  initializerOf,
  fieldWritesOf,
} from './shared.js';
import { objectValueTrace, wholeObjectTrace, valueLeaves } from './nosql.js';
import type { CallExpression, Expression, NewExpression, ObjectLiteralElementLike } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'prisma-operator-injection';
// `findUnique` and `upsert` reject operator objects on their unique fields, so only the methods that
// take a full filter are checked.
const filterMethods = new Set([
  'findFirst',
  'findFirstOrThrow',
  'findMany',
  'count',
  'aggregate',
  'groupBy',
  'updateMany',
  'updateManyAndReturn',
  'deleteMany',
]);
const logicalKeys = new Set(['AND', 'OR', 'NOT']);
// Relation filters hold a nested `where` of the related model.
const relationFilterKeys = new Set(['some', 'every', 'none', 'is', 'isNot']);
// Scalar, list, JSON and composite filter operators: Prisma validates each one's value, so only a
// spread into the filter object adds operators. Any other key in a nested filter is a field of a
// related model or composite type.
const scalarFilterKeys = new Set([
  'equals',
  'in',
  'notIn',
  'lt',
  'lte',
  'gt',
  'gte',
  'not',
  'contains',
  'startsWith',
  'endsWith',
  'mode',
  'search',
  'has',
  'hasEvery',
  'hasSome',
  'isEmpty',
  'isSet',
  'path',
  'string_contains',
  'string_starts_with',
  'string_ends_with',
  'array_contains',
  'array_starts_with',
  'array_ends_with',
]);
// Bounds the nested relation filters followed.
const maxNestingDepth = 4;

function message(label: string) {
  return `\`${label}\` is used as a Prisma \`where\` value and can be an object such as \`{ "not": "" }\`, which Prisma reads as a filter and which changes what the query matches. Pass \`String(value)\` or wrap it as \`{ equals: value }\`, or validate the body with a schema.`;
}

// The generated client lives in `@prisma/client`, or in `.prisma/client` behind it.
function isPrismaModule(module: string | undefined) {
  return module !== undefined && /^(?:@prisma\/|\.prisma(?:\/|$))/.test(module);
}

function isPrismaClientFactory(created: CallExpression | NewExpression, context: SecurityRuleContext) {
  const library = context.libraryCall(created);
  return ts.isNewExpression(created) && isPrismaModule(library?.module) && calledExport(library) === 'PrismaClient';
}

// `prisma.user.findMany(...)`: a model delegate whose types come from the Prisma client, or a
// delegate of a client created here with `new PrismaClient()`, also when the delegate was saved
// first (`const users = prisma.user`).
function isPrismaDelegateCall(call: CallExpression, context: SecurityRuleContext) {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return false;
  let delegate = ts.skipOuterExpressions(callee.expression);
  if (ts.isIdentifier(delegate)) {
    const saved = initializerOf(delegate, context.checker);
    if (saved) delegate = ts.skipOuterExpressions(saved);
  }
  if (!ts.isPropertyAccessExpression(delegate)) return false;
  if (isPrismaModule(context.libraryCall(call)?.module)) return true;
  return createdBy(delegate.expression, (created) => isPrismaClientFactory(created, context), context.checker);
}

function propertyKey(property: ObjectLiteralElementLike): string | undefined {
  const name = property.name;
  return name && (ts.isIdentifier(name) || ts.isStringLiteralLike(name)) ? name.text : undefined;
}

// `where: req.body` or `where: req.body.filter`: a request object or any request value that can be one.
function reportWhole(node: Expression, context: SecurityRuleContext) {
  const trace = wholeObjectTrace(node, context) ?? objectValueTrace(node, context);
  if (trace) reportTraced(context, node, ruleId, message(trace.label), trace);
}

function reportValue(node: Expression, context: SecurityRuleContext) {
  for (const leaf of valueLeaves(node, context.checker)) {
    // An object or array built here is a filter the code chose, such as `{ contains: term }`.
    if (ts.isObjectLiteralExpression(leaf) || ts.isArrayLiteralExpression(leaf)) continue;
    const trace = objectValueTrace(leaf, context);
    if (trace) return reportTraced(context, node, ruleId, message(trace.label), trace);
  }
}

// `AND: [...]`, `OR: [...]` and `NOT: {...}` hold nested `where` objects, also through a local
// `const` array; a request array spread into them supplies whole `where` objects.
function checkLogical(value: Expression, context: SecurityRuleContext, depth: number) {
  let node = ts.skipOuterExpressions(value);
  const saved = ts.isIdentifier(node) ? initializerOf(node, context.checker) : undefined;
  if (saved && ts.isArrayLiteralExpression(ts.skipOuterExpressions(saved))) node = ts.skipOuterExpressions(saved);
  const branches = ts.isArrayLiteralExpression(node) ? node.elements : [node];
  for (const branch of branches) {
    if (ts.isSpreadElement(branch)) reportWhole(branch.expression, context);
    else checkWhere(branch, context, depth);
  }
}

// A filter object the code wrote under a field: its operators (`{ equals: email }`) are validated
// by Prisma, a relation filter (`{ some: {...} }`) or a related field (`author: { email }`) is
// checked as a nested `where`, and a request object spread into it adds operators.
function checkNestedFilter(node: Expression, context: SecurityRuleContext, depth: number) {
  if (!ts.isObjectLiteralExpression(node)) return;
  for (const property of node.properties) {
    if (ts.isSpreadAssignment(property)) {
      reportWhole(property.expression, context);
      continue;
    }
    const key = propertyKey(property);
    if (depth >= maxNestingDepth || key === undefined || scalarFilterKeys.has(key)) continue;
    const value = ts.isShorthandPropertyAssignment(property)
      ? property.name
      : ts.isPropertyAssignment(property)
        ? property.initializer
        : undefined;
    if (!value) continue;
    if (relationFilterKeys.has(key)) checkWhere(value, context, depth + 1);
    else checkField(key, value, context, depth + 1);
  }
}

function checkField(key: string | undefined, value: Expression, context: SecurityRuleContext, depth: number) {
  if (key !== undefined && logicalKeys.has(key)) return checkLogical(value, context, depth);
  const node = ts.skipOuterExpressions(value);
  if (ts.isObjectLiteralExpression(node)) return checkNestedFilter(node, context, depth);
  reportValue(node, context);
}

function checkWhere(where: Expression, context: SecurityRuleContext, depth = 0) {
  const literal = localLiteral(where, context);
  if (!literal) return reportWhole(where, context);
  for (const property of literal.properties) {
    if (ts.isSpreadAssignment(property)) reportWhole(property.expression, context);
    else if (ts.isShorthandPropertyAssignment(property)) checkField(property.name.text, property.name, context, depth);
    else if (ts.isPropertyAssignment(property)) checkField(propertyKey(property), property.initializer, context, depth);
  }
  // `const where = {}; where.email = req.body.email`: fields written after the literal.
  const named = ts.skipOuterExpressions(where);
  if (!ts.isIdentifier(named)) return;
  for (const { name, assignment } of fieldWritesOf(named, context.checker))
    checkField(name, assignment.right, context, depth);
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const method = methodName(call);
  if (!method || !filterMethods.has(method) || !call.arguments.length) return;
  if (!isPrismaDelegateCall(call, context)) return;
  const options = localLiteral(call.arguments[0], context);
  // `findMany(req.body)`: the request writes the `where` itself.
  if (!options) return reportWhole(call.arguments[0], context);
  for (const property of options.properties)
    if (ts.isSpreadAssignment(property)) reportWhole(property.expression, context);
  const where = options.properties.find((property) => propertyKey(property) === 'where');
  if (where && ts.isPropertyAssignment(where)) checkWhere(where.initializer, context);
  else if (where && ts.isShorthandPropertyAssignment(where)) checkWhere(where.name, context);
}

export { check };
