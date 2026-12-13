import { isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { ts } from '../../shared/analysis/compiler.js';
import type { CheckerAdapter } from '../../shared/types.js';
import type { Expression, Node, Statement, VariableDeclaration, WhileStatement } from 'typescript';

function isAscendingComparison(kind: number): boolean {
  return kind === ts.SyntaxKind.LessThanToken || kind === ts.SyntaxKind.LessThanEqualsToken;
}

function isMeasurementComparison(kind: number): boolean {
  return (
    isAscendingComparison(kind) ||
    kind === ts.SyntaxKind.GreaterThanToken ||
    kind === ts.SyntaxKind.GreaterThanEqualsToken
  );
}

function nameOf(node: Node | undefined): string | undefined {
  return node && ts.isIdentifier(node) ? node.text : undefined;
}

function numberIs(node: Node, value: string): boolean {
  return ts.isNumericLiteral(node) && node.text === value;
}

function variable(statement: Statement, constant = false) {
  if (!ts.isVariableStatement(statement) || statement.declarationList.declarations.length !== 1) return;
  if (constant && (statement.declarationList.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const) return;
  return bindingValue(statement.declarationList.declarations[0]);
}

function bindingValue(binding: VariableDeclaration) {
  const name = nameOf(binding.name);
  if (name && binding.initializer) return { name, value: ts.skipOuterExpressions(binding.initializer) };
}

function isPureLiteralSetup(value: Expression): boolean {
  return (
    ts.isNumericLiteral(value) ||
    ts.isStringLiteralLike(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  );
}

function binary(node: Node, kind: number) {
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === kind) return node;
}

function midpointOf(expression: Expression, lower: string, upper: string, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(expression) || expression.arguments.length !== 1) return false;
  const method = expression.expression;
  if (
    !ts.isPropertyAccessExpression(method) ||
    method.name.text !== 'floor' ||
    !isUnshadowedGlobal(method.expression, 'Math', checker)
  )
    return false;
  const division = binary(ts.skipOuterExpressions(expression.arguments[0]), ts.SyntaxKind.SlashToken);
  if (!division || !numberIs(division.right, '2')) return false;
  const sum = binary(ts.skipOuterExpressions(division.left), ts.SyntaxKind.PlusToken);
  return (
    sum !== undefined &&
    ((nameOf(sum.left) === lower && nameOf(sum.right) === upper) ||
      (nameOf(sum.left) === upper && nameOf(sum.right) === lower))
  );
}

function intervalStart(loop: WhileStatement, lower: string, upper: string, checker: CheckerAdapter) {
  if (!ts.isBlock(loop.parent)) return;
  const previous = loop.parent.statements.indexOf(loop);
  const bindings = new Map<string, Expression>();
  for (let index = previous - 1; index >= 0 && !(bindings.has(lower) && bindings.has(upper)); index--) {
    const next = loop.parent.statements[index];
    if (!ts.isVariableStatement(next) || (next.declarationList.flags & ts.NodeFlags.BlockScoped) === 0) return;
    for (const declaration of next.declarationList.declarations) {
      const binding = bindingValue(declaration);
      if (!binding || bindings.has(binding.name)) return;
      if (binding.name !== lower && binding.name !== upper && !isPureLiteralSetup(binding.value)) return;
      bindings.set(binding.name, binding.value);
    }
  }
  const first = bindings.get(lower);
  const last = bindings.get(upper);
  if (!first || !numberIs(first, '0') || !last || !ts.isPropertyAccessExpression(last)) return;
  const text = nameOf(last.expression);
  if (
    last.name.text === 'length' &&
    text &&
    (checker.getTypeAtLocation(last.expression).flags & ts.TypeFlags.StringLike) !== 0
  )
    return { text, bindings };
}

function prefixWrite(statement: Statement, text: string, midpoint: string): string | undefined {
  if (!ts.isExpressionStatement(statement)) return;
  const assignment = binary(statement.expression, ts.SyntaxKind.EqualsToken);
  if (!assignment || !ts.isPropertyAccessExpression(assignment.left) || assignment.left.name.text !== 'textContent')
    return;
  const prefix = assignment.right;
  if (
    !ts.isCallExpression(prefix) ||
    prefix.arguments.length !== 2 ||
    !ts.isPropertyAccessExpression(prefix.expression)
  )
    return;
  const { expression: source, name } = prefix.expression;
  if (
    name.text === 'substring' &&
    nameOf(source) === text &&
    numberIs(prefix.arguments[0], '0') &&
    nameOf(prefix.arguments[1]) === midpoint
  )
    return nameOf(assignment.left.expression);
}

function movedBound(branch: Statement, midpoint: string, outputs: ReadonlySet<string>): string | undefined {
  const statements = ts.isBlock(branch) ? branch.statements : [branch];
  if (!statements.length || statements.length > 2) return;
  const last = statements.at(-1);
  if (!last || !ts.isExpressionStatement(last)) return;
  const assignment = binary(last.expression, ts.SyntaxKind.EqualsToken);
  if (!assignment) return;
  if (statements.length === 2) {
    const [before] = statements;
    const store = ts.isExpressionStatement(before) && binary(before.expression, ts.SyntaxKind.EqualsToken);
    const output = store && nameOf(store.left);
    if (!store || !output || !outputs.has(output) || nameOf(store.right) !== midpoint) return;
  }
  const target = nameOf(assignment.left);
  if (!target) return;
  if (nameOf(assignment.right) === midpoint) return '=' + target;
  if (!ts.isBinaryExpression(assignment.right)) return;
  const { left, right, operatorToken } = assignment.right;
  if (nameOf(left) !== midpoint || !numberIs(right, '1')) return;
  if (operatorToken.kind === ts.SyntaxKind.PlusToken) return '+' + target;
  if (operatorToken.kind === ts.SyntaxKind.MinusToken) return '-' + target;
}

function measuredReceiver(value: Expression, layoutRead: Node): string | undefined {
  if (!ts.isPropertyAccessExpression(value)) return;
  if (value === layoutRead) return nameOf(value.expression);
  if (!['width', 'height'].includes(value.name.text) || value.expression !== layoutRead) return;
  if (ts.isCallExpression(layoutRead) && ts.isPropertyAccessExpression(layoutRead.expression))
    return nameOf(layoutRead.expression.expression);
}

// The next prefix cannot be chosen until the current prefix is measured, and the interval halves.
export function isMeasuredTextBinaryProbe(loop: Node, layoutRead: Node, checker: CheckerAdapter): boolean {
  if (!ts.isWhileStatement(loop) || !ts.isBlock(loop.statement) || loop.statement.statements.length !== 4) return false;
  const condition = ts.skipOuterExpressions(loop.expression);
  if (!ts.isBinaryExpression(condition) || !isAscendingComparison(condition.operatorToken.kind)) return false;
  const lower = nameOf(condition.left);
  const upper = nameOf(condition.right);
  if (!lower || !upper || lower === upper) return false;
  const [pivot, write, read, decision] = loop.statement.statements;
  const start = intervalStart(loop, lower, upper, checker);
  const midpoint = variable(pivot, true);
  if (
    !start ||
    !midpoint ||
    [lower, upper].includes(midpoint.name) ||
    !midpointOf(midpoint.value, lower, upper, checker)
  )
    return false;
  const receiver = prefixWrite(write, start.text, midpoint.name);
  const measured = variable(read, true);
  if (!receiver || !measured || measuredReceiver(measured.value, layoutRead) !== receiver) return false;
  if (!ts.isIfStatement(decision) || !decision.elseStatement || !ts.isBinaryExpression(decision.expression))
    return false;
  const comparison = decision.expression;
  if (!isMeasurementComparison(comparison.operatorToken.kind)) return false;
  const target = nameOf(comparison.left) === measured.name ? comparison.right : comparison.left;
  if (nameOf(comparison.left) !== measured.name && nameOf(comparison.right) !== measured.name) return false;
  if ((!ts.isIdentifier(target) && !ts.isNumericLiteral(target)) || nameOf(target) === measured.name) return false;
  const outputs = new Set([...start.bindings.keys()].filter((name) => name !== lower && name !== upper));
  const updates = [
    movedBound(decision.thenStatement, midpoint.name, outputs),
    movedBound(decision.elseStatement, midpoint.name, outputs),
  ];
  // hi = mid shrinks a half-open interval, but a closed interval can stall when lo === hi.
  const upperShrinks =
    updates.includes('-' + upper) ||
    (condition.operatorToken.kind === ts.SyntaxKind.LessThanToken && updates.includes('=' + upper));
  return updates.includes('+' + lower) && upperShrinks;
}
