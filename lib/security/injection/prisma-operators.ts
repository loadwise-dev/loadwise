// `prisma-operator-injection`: request data that can arrive as an object used as a field value in a
// Prisma `where`. Prisma reads `{ "not": "" }` or `{ "startsWith": "" }` there as a filter, so a
// lookup by a secret value can match any row.
import { ts } from '../../shared/analysis/compiler.js';
import { effectiveProperty, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { referencesOf } from '../auth-crypto/shared.js';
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
import type {
  ArrayLiteralExpression,
  BinaryExpression,
  CallExpression,
  Expression,
  NewExpression,
  Node,
  ObjectLiteralExpression,
} from 'typescript';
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

interface WhereTraversal {
  query: CallExpression;
  active: Set<ObjectLiteralExpression | ArrayLiteralExpression>;
}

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
    else {
      const type = context.checker.getTypeAtLocation(delegate).getSymbol()?.name;
      return (
        !!type?.endsWith('Delegate') && context.isPackageType(delegate, ['@prisma/client', '.prisma/client'], [type])
      );
    }
  }
  if (!ts.isPropertyAccessExpression(delegate)) return false;
  if (isPrismaModule(context.libraryCall(call)?.module)) return true;
  return createdBy(delegate.expression, (created) => isPrismaClientFactory(created, context), context.checker);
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

// A spread can be inspected as an authored array when its local binding has no other use that could
// mutate or share it before the spread.
function authoredSpread(value: Expression, context: SecurityRuleContext): ArrayLiteralExpression | undefined {
  const node = ts.skipOuterExpressions(value);
  if (ts.isArrayLiteralExpression(node)) return node;
  if (!ts.isIdentifier(node)) return;
  const declaration = context.checker.getSymbolAtLocation(node)?.valueDeclaration;
  const stored = initializerOf(node, context.checker);
  if (
    !stored ||
    !ts.isArrayLiteralExpression(stored) ||
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !ts.isIdentifier(declaration.name) ||
    declaration.getSourceFile() !== node.getSourceFile()
  )
    return;
  if (referencesOf(declaration.name, node.getSourceFile(), context.checker).every((use) => use === node)) return stored;
}

// Authored arrays hold individual filter objects. A spread we cannot resolve can supply whole filters.
function checkLogical(value: Expression, context: SecurityRuleContext, traversal: WhereTraversal, depth: number) {
  let node = ts.skipOuterExpressions(value);
  const saved = ts.isIdentifier(node) ? initializerOf(node, context.checker) : undefined;
  if (saved && ts.isArrayLiteralExpression(ts.skipOuterExpressions(saved))) node = ts.skipOuterExpressions(saved);
  if (!ts.isArrayLiteralExpression(node)) return checkWhere(node, context, traversal, depth);
  if (traversal.active.has(node)) return;
  traversal.active.add(node);
  for (const branch of node.elements) {
    if (!ts.isSpreadElement(branch)) {
      checkWhere(branch, context, traversal, depth);
      continue;
    }
    const authored = authoredSpread(branch.expression, context);
    if (authored) checkLogical(authored, context, traversal, depth);
    else reportWhole(branch.expression, context);
  }
  traversal.active.delete(node);
}

// A filter object the code wrote under a field: its operators (`{ equals: email }`) are validated
// by Prisma, a relation filter (`{ some: {...} }`) or a related field (`author: { email }`) is
// checked as a nested `where`, and a request object spread into it adds operators.
function checkNestedFilter(node: Expression, context: SecurityRuleContext, traversal: WhereTraversal, depth: number) {
  if (!ts.isObjectLiteralExpression(node)) return;
  for (const property of node.properties) {
    if (ts.isSpreadAssignment(property)) {
      reportWhole(property.expression, context);
      continue;
    }
    const key = staticPropertyName(property.name);
    if (depth >= maxNestingDepth || key === undefined || scalarFilterKeys.has(key)) continue;
    const value = ts.isShorthandPropertyAssignment(property)
      ? property.name
      : ts.isPropertyAssignment(property)
        ? property.initializer
        : undefined;
    if (!value) continue;
    if (relationFilterKeys.has(key)) checkWhere(value, context, traversal, depth + 1);
    else checkField(key, value, context, traversal, depth + 1);
  }
}

function checkField(
  key: string | undefined,
  value: Expression,
  context: SecurityRuleContext,
  traversal: WhereTraversal,
  depth: number,
) {
  if (key !== undefined && logicalKeys.has(key)) return checkLogical(value, context, traversal, depth);
  const node = ts.skipOuterExpressions(value);
  if (ts.isObjectLiteralExpression(node)) return checkNestedFilter(node, context, traversal, depth);
  reportValue(node, context);
}

// A plain assignment statement runs before a later statement in the same block. A query in another
// invocation or loop iteration can observe an earlier value, so keep that alternative.
function overwritesBeforeQuery(assignment: BinaryExpression, query: CallExpression): boolean {
  if (assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken || !ts.isExpressionStatement(assignment.parent))
    return false;
  const block = assignment.parent.parent;
  if (!ts.isBlock(block) && !ts.isSourceFile(block)) return false;
  for (let current: Node = query; current.parent; current = current.parent) {
    if (ts.isFunctionLike(current) || ts.isIterationStatement(current, false)) return false;
    if (current.parent === block) return true;
  }
  return false;
}

function checkWhere(where: Expression, context: SecurityRuleContext, traversal: WhereTraversal, depth = 0) {
  const literal = localLiteral(where, context);
  if (!literal) return reportWhole(where, context);
  if (traversal.active.has(literal)) return;
  traversal.active.add(literal);

  const named = ts.skipOuterExpressions(where);
  const query = traversal.query;
  const writes = ts.isIdentifier(named)
    ? fieldWritesOf(named, context.checker).filter(
        ({ assignment }) => assignment.getSourceFile() === query.getSourceFile() && assignment.end <= query.pos,
      )
    : [];
  const overwrites = new Map<string, number>();
  for (const { name, assignment } of writes)
    if (name !== undefined && overwritesBeforeQuery(assignment, query)) overwrites.set(name, assignment.pos);

  for (const property of literal.properties) {
    if (ts.isSpreadAssignment(property)) {
      reportWhole(property.expression, context);
      continue;
    }
    const name = staticPropertyName(property.name);
    if (name !== undefined && overwrites.has(name)) continue;
    if (ts.isShorthandPropertyAssignment(property)) checkField(name, property.name, context, traversal, depth);
    else if (ts.isPropertyAssignment(property)) checkField(name, property.initializer, context, traversal, depth);
  }
  for (const { name, assignment } of writes)
    if (name === undefined || (overwrites.get(name) ?? assignment.pos) <= assignment.pos)
      checkField(name, assignment.right, context, traversal, depth);
  traversal.active.delete(literal);
}

function checkWhereProperty(property: Node, call: CallExpression, context: SecurityRuleContext) {
  const traversal: WhereTraversal = { query: call, active: new Set() };
  if (ts.isPropertyAssignment(property)) checkWhere(property.initializer, context, traversal);
  else if (ts.isShorthandPropertyAssignment(property)) checkWhere(property.name, context, traversal);
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const method = methodName(call);
  if (!method || !filterMethods.has(method) || !call.arguments.length) return;
  if (!isPrismaDelegateCall(call, context)) return;
  const options = localLiteral(call.arguments[0], context);
  if (!options) return reportWhole(call.arguments[0], context);
  const where = effectiveProperty(options, 'where', {
    resolveSpread: (expression) => localLiteral(expression, context),
  });
  if (!where) return;
  if (where === 'unknown') {
    for (const property of options.properties.toReversed()) {
      if (staticPropertyName(property.name) === 'where') {
        return checkWhereProperty(property, call, context);
      }
      if (ts.isSpreadAssignment(property) && !localLiteral(property.expression, context))
        reportWhole(property.expression, context);
    }
    return;
  }
  checkWhereProperty(where, call, context);
}

export { check };
