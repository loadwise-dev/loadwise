// `prisma-operator-injection`: request data that can arrive as an object used as a field value in a
// Prisma `where`. Prisma reads `{ "not": "" }` or `{ "startsWith": "" }` there as a filter, so a
// lookup by a secret value can match any row.
import { ts } from '../../performance/engine/compiler.js';
import { reportTraced, methodName, createdBy, calledExport, initializerOf } from './shared.js';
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
  'updateMany',
  'updateManyAndReturn',
  'deleteMany',
]);
const logicalKeys = new Set(['AND', 'OR', 'NOT']);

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
// delegate of a client created here with `new PrismaClient()`.
function isPrismaDelegateCall(call: CallExpression, context: SecurityRuleContext) {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return false;
  const delegate = ts.skipOuterExpressions(callee.expression);
  if (!ts.isPropertyAccessExpression(delegate)) return false;
  if (isPrismaModule(context.libraryCall(call)?.module)) return true;
  return createdBy(delegate.expression, (created) => isPrismaClientFactory(created, context), context.checker);
}

function propertyKey(property: ObjectLiteralElementLike): string | undefined {
  const name = property.name;
  return name && (ts.isIdentifier(name) || ts.isStringLiteralLike(name)) ? name.text : undefined;
}

// The object literal an expression is, or that a local `const` holds.
function localLiteral(node: Expression, context: SecurityRuleContext) {
  const value = ts.skipOuterExpressions(node);
  if (ts.isObjectLiteralExpression(value)) return value;
  const initializer = ts.isIdentifier(value) ? initializerOf(value, context.checker) : undefined;
  const local = initializer && ts.skipOuterExpressions(initializer);
  return local && ts.isObjectLiteralExpression(local) ? local : undefined;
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

// `AND: [...]`, `OR: [...]` and `NOT: {...}` hold nested `where` objects.
function checkLogical(value: Expression, context: SecurityRuleContext) {
  const node = ts.skipOuterExpressions(value);
  const branches = ts.isArrayLiteralExpression(node) ? node.elements : [node];
  for (const branch of branches) {
    if (ts.isSpreadElement(branch)) continue;
    checkWhere(branch, context);
  }
}

function checkField(key: string | undefined, value: Expression, context: SecurityRuleContext) {
  if (key !== undefined && logicalKeys.has(key)) return checkLogical(value, context);
  const node = ts.skipOuterExpressions(value);
  // A nested filter the code wrote (`{ equals: email }`) is validated per operator by Prisma; only a
  // request object spread into it adds operators.
  if (ts.isObjectLiteralExpression(node)) {
    for (const property of node.properties)
      if (ts.isSpreadAssignment(property)) reportWhole(property.expression, context);
    return;
  }
  reportValue(node, context);
}

function checkWhere(where: Expression, context: SecurityRuleContext) {
  const literal = localLiteral(where, context);
  if (!literal) return reportWhole(where, context);
  for (const property of literal.properties) {
    if (ts.isSpreadAssignment(property)) reportWhole(property.expression, context);
    else if (ts.isShorthandPropertyAssignment(property)) checkField(property.name.text, property.name, context);
    else if (ts.isPropertyAssignment(property)) checkField(propertyKey(property), property.initializer, context);
  }
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const method = methodName(call);
  if (!method || !filterMethods.has(method) || !call.arguments.length) return;
  if (!isPrismaDelegateCall(call, context)) return;
  const options = localLiteral(call.arguments[0], context);
  const where = options?.properties.find((property) => propertyKey(property) === 'where');
  if (where && ts.isPropertyAssignment(where)) checkWhere(where.initializer, context);
  else if (where && ts.isShorthandPropertyAssignment(where)) checkWhere(where.name, context);
}

export { check, localLiteral };
