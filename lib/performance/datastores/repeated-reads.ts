import { ts } from '../../shared/analysis/compiler.js';
import { findRepeatOwner, isStandardArrayCall } from '../collections/repeated.js';
import { isBatchCollection } from '../query-loops/query-loops.js';
import { awaitedResult, consumesLazyQuery } from '../query-loops/query-results.js';
import { searchClientOwner } from './search-clients.js';
import { supabaseRead, supabaseReadSteps } from './supabase.js';
import type { CallExpression, Expression, Identifier, Node, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const dynamoPointReads = [
  { packages: ['@aws-sdk/client-dynamodb'], client: 'DynamoDBClient', command: 'GetItemCommand' },
  { packages: ['@aws-sdk/lib-dynamodb'], client: 'DynamoDBDocumentClient', command: 'GetCommand' },
];

interface DatastoreRead {
  owner: string;
  inValues?: Expression[];
}

function datastoreRead(
  call: CallExpression,
  access: PropertyAccessExpression,
  context: PerformanceRuleContext,
): DatastoreRead | undefined {
  if (access.name.text === 'get' || access.name.text === 'search') {
    const owner = searchClientOwner(access, context);
    return owner ? { owner } : undefined;
  }
  if (supabaseReadSteps.has(access.name.text) && consumesLazyQuery(call, context.checker)) {
    const read = supabaseRead(call, context);
    if (read) return { owner: 'Supabase', inValues: read.inValues };
  }
  const first = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (access.name.text !== 'send' || !first || !ts.isNewExpression(first)) return;
  if (
    dynamoPointReads.some(
      ({ packages, client, command }) =>
        context.isPackageType(access.expression, packages, [client]) &&
        context.isPackageType(first, packages, [command]),
    )
  )
    return { owner: 'DynamoDB' };
}

function projectionRoot(expression: Expression, checker: CheckerAdapter): Expression {
  let value = ts.skipOuterExpressions(expression);
  while (
    ts.isPropertyAccessExpression(value) ||
    ts.isElementAccessExpression(value) ||
    (ts.isCallExpression(value) &&
      ts.isPropertyAccessExpression(value.expression) &&
      value.expression.name.text === 'at' &&
      isStandardArrayCall(value, checker))
  ) {
    value = ts.skipOuterExpressions(
      ts.isCallExpression(value) && ts.isPropertyAccessExpression(value.expression)
        ? value.expression.expression
        : value.expression,
    );
  }
  return value;
}

function declarationOf(identifier: Identifier, checker: CheckerAdapter): Node | undefined {
  const parent = identifier.parent;
  const symbol =
    ts.isShorthandPropertyAssignment(parent) && parent.name === identifier
      ? checker.getShorthandAssignmentValueSymbol(parent)
      : checker.getSymbolAtLocation(identifier);
  return symbol?.valueDeclaration;
}

function readsBinding(node: Node, declaration: Node, checker: CheckerAdapter): boolean {
  if (ts.isFunctionLike(node)) return false;
  if (ts.isIdentifier(node)) {
    if (
      (ts.isPropertyAssignment(node.parent) || ts.isPropertyAccessExpression(node.parent)) &&
      node.parent.name === node
    )
      return false;
    return declarationOf(node, checker) === declaration;
  }
  return Boolean(ts.forEachChild(node, (child) => readsBinding(child, declaration, checker) || undefined));
}

function reusedCursor(assignment: Expression, call: CallExpression, loop: Node, checker: CheckerAdapter) {
  const value = ts.skipOuterExpressions(assignment);
  if (
    !ts.isBinaryExpression(value) ||
    value.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
    !ts.isIdentifier(value.left)
  )
    return;
  const declaration = declarationOf(value.left, checker);
  if (!declaration || declaration.getSourceFile() !== loop.getSourceFile() || declaration.pos >= loop.pos) return;
  if (call.arguments.some((argument) => readsBinding(argument, declaration, checker))) return value.right;
}

function hasCursorUpdate(call: CallExpression, loop: Node, checker: CheckerAdapter): boolean {
  const awaited = awaitedResult(call);
  if (!awaited) return false;
  const statement = ts.findAncestor(awaited, ts.isStatement);
  if (!statement) return false;
  if (ts.isExpressionStatement(statement)) {
    const update = reusedCursor(statement.expression, call, loop, checker);
    return !!update && projectionRoot(update, checker) === awaited;
  }
  if (!ts.isVariableStatement(statement) || !ts.isBlock(statement.parent) || statement.parent.parent !== loop)
    return false;
  const result = statement.declarationList.declarations.find(({ initializer }) =>
    initializer ? projectionRoot(initializer, checker) === awaited : false,
  );
  if (!result || !ts.isIdentifier(result.name)) return false;
  const siblings = statement.parent.statements;
  return siblings.slice(siblings.indexOf(statement) + 1).some((next) => {
    if (!ts.isExpressionStatement(next)) return false;
    const update = reusedCursor(next.expression, call, loop, checker);
    const value = update && projectionRoot(update, checker);
    return value !== undefined && ts.isIdentifier(value) && declarationOf(value, checker) === result;
  });
}

function skipsDatastoreRead(call: CallExpression, read: DatastoreRead, checker: CheckerAdapter): boolean {
  const owner = findRepeatOwner(call, checker);
  if (!owner) return false;
  return (
    read.inValues?.some((values) => isBatchCollection(values, owner, checker)) === true ||
    (!ts.isFunctionLike(owner) && hasCursorUpdate(call, owner, checker))
  );
}

export { datastoreRead, skipsDatastoreRead };
