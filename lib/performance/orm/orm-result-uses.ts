import { ts } from '../../shared/analysis/compiler.js';
import { isDiscardedValue, outsideWrappers } from '../query-loops/query-results.js';
import type { AwaitExpression, Block, CallExpression, Expression, MemberName, Node, SyntaxKind } from 'typescript';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const logicalOperators = (): readonly SyntaxKind[] => [
  ts.SyntaxKind.AmpersandAmpersandToken,
  ts.SyntaxKind.BarBarToken,
];

const identifierCounts = new WeakMap<Block, Map<string, number>>();

function isNullish(expression: Expression) {
  const value = ts.skipOuterExpressions(expression);
  return value.kind === ts.SyntaxKind.NullKeyword || (ts.isIdentifier(value) && value.text === 'undefined');
}

// The value a truthiness test reads: `x`, `!x`, `!!x`, `Boolean(x)`, `x != null`, `x !== null` or
// `x !== undefined`.
function testedValue(expression: Expression, allowBare: boolean): Expression | undefined {
  let value: Expression = ts.skipOuterExpressions(expression);
  if (ts.isPrefixUnaryExpression(value) && value.operator === ts.SyntaxKind.ExclamationToken) {
    value = ts.skipOuterExpressions(value.operand);
    if (ts.isPrefixUnaryExpression(value) && value.operator === ts.SyntaxKind.ExclamationToken)
      value = ts.skipOuterExpressions(value.operand);
    return value;
  }
  if (
    ts.isCallExpression(value) &&
    ts.isIdentifier(value.expression) &&
    value.expression.text === 'Boolean' &&
    value.arguments.length === 1
  )
    return ts.skipOuterExpressions(value.arguments[0]);
  if (
    ts.isBinaryExpression(value) &&
    ((value.operatorToken.kind === ts.SyntaxKind.ExclamationEqualsToken &&
      ts.skipOuterExpressions(value.right).kind === ts.SyntaxKind.NullKeyword) ||
      (value.operatorToken.kind === ts.SyntaxKind.ExclamationEqualsEqualsToken && isNullish(value.right)))
  )
    return ts.skipOuterExpressions(value.left);
  if (allowBare) return value;
}

function usedOnlyInNextCondition(declaration: Node) {
  if (
    !ts.isVariableDeclaration(declaration) ||
    !ts.isIdentifier(declaration.name) ||
    declaration.type ||
    !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)
  )
    return false;
  const statement = declaration.parent.parent;
  const block = statement.parent;
  if (!ts.isVariableStatement(statement) || !ts.isBlock(block)) return false;
  const guard = block.statements[block.statements.indexOf(statement) + 1];
  if (!guard || (!ts.isIfStatement(guard) && !ts.isReturnStatement(guard)) || !guard.expression) return false;
  // `return row` hands the entity on; only a boolean form of it is an existence test.
  const condition = testedValue(guard.expression, ts.isIfStatement(guard));
  if (!condition || !ts.isIdentifier(condition) || condition.text !== declaration.name.text) return false;
  // Include closures and shorthand object properties. A same-spelled identifier in another scope
  // can only prevent a suggestion. Count once per block to avoid rescans for consecutive queries.
  let counts = identifierCounts.get(block);
  if (!counts) {
    const tally = new Map<string, number>();
    function count(node: Node) {
      if (ts.isIdentifier(node)) tally.set(node.text, (tally.get(node.text) ?? 0) + 1);
      ts.forEachChild(node, count);
    }
    count(block);
    identifierCounts.set(block, tally);
    counts = tally;
  }
  return counts.get(condition.text) === 2 && !counts.has('eval');
}

function existenceUse(
  call: CallExpression,
  awaited: AwaitExpression | undefined,
  method: string,
): 'exists' | 'existsBy' | undefined {
  if (!awaited || !['findOne', 'findOneBy'].includes(method) || call.arguments.length !== 1) return;
  // Changing the method also changes the return type. Leave explicitly asserted
  // entities and Promise<Entity> values alone, even if their final use is boolean.
  let operand: Expression = awaited.expression;
  while (ts.isParenthesizedExpression(operand)) operand = operand.expression;
  if (operand !== call) return;
  const options = ts.skipOuterExpressions(call.arguments[0]);
  if (!ts.isObjectLiteralExpression(options) || !options.properties.length) return;
  if (method === 'findOne') {
    const [property] = options.properties;
    if (
      options.properties.length !== 1 ||
      !ts.isPropertyAssignment(property) ||
      ts.isComputedPropertyName(property.name) ||
      property.name.text !== 'where' ||
      !ts.isObjectLiteralExpression(ts.skipOuterExpressions(property.initializer))
    )
      return;
  }
  let value: Node = awaited;
  while (ts.isParenthesizedExpression(value.parent)) value = value.parent;
  while (ts.isBinaryExpression(value.parent) && logicalOperators().includes(value.parent.operatorToken.kind)) {
    value = value.parent;
    while (ts.isParenthesizedExpression(value.parent)) value = value.parent;
  }
  const use = value.parent;
  if (
    usedOnlyInNextCondition(use) ||
    (ts.isPrefixUnaryExpression(use) && use.operator === ts.SyntaxKind.ExclamationToken) ||
    (ts.isIfStatement(use) && use.expression === value) ||
    (ts.isConditionalExpression(use) && use.condition === value)
  )
    return method === 'findOne' ? 'exists' : 'existsBy';
}

function lengthRead(awaited: AwaitExpression | undefined): MemberName | undefined {
  if (!awaited) return;
  const expression = outsideWrappers(awaited);
  const access = expression.parent;
  if (!ts.isPropertyAccessExpression(access) || access.expression !== expression || access.name.text !== 'length')
    return;
  const use = outsideWrappers(access);
  if (!ts.isAssignmentTarget(access) && !ts.isDeleteExpression(use.parent) && !isDiscardedValue(use))
    return access.name;
}

export { existenceUse, lengthRead };
