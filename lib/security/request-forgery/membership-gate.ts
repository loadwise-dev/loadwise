// A path built from a request value that a project lookup helper has already matched against a
// collection the caller does not supply, with an early exit when the lookup found nothing (see
// `memberOnlyParameters` in lib/shared/analysis/function-summaries.ts). The collection's entries are
// not checked, so the finding stays visible with a reason.
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { functionSummaries } from '../../shared/analysis/function-summaries.js';
import { isReassigned } from '../taint/guards.js';
import { referencedValues, strip } from './shared.js';
import type { Block, CallExpression, Expression, IfStatement, Node, Statement } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext, SymbolAdapter } from '../../shared/types.js';

const membershipGateReason =
  'The value is matched by a lookup helper against a collection the request does not supply before this path is built. Confirm the collection holds only intended file names.';

function symbolOf(node: Node, checker: CheckerAdapter): SymbolAdapter | undefined {
  return ts.isIdentifier(node) ? checker.getSymbolAtLocation(node) : undefined;
}

// `value == null`, `value === undefined`, `!value` and `||` chains with one of these, true only
// when `value` is null or undefined (or, for `!value`, falsy: reaching past the check proves a
// value that is neither).
function impliesNullish(condition: Expression, result: SymbolAdapter, checker: CheckerAdapter): boolean {
  const value = strip(condition);
  if (ts.isPrefixUnaryExpression(value) && value.operator === ts.SyntaxKind.ExclamationToken)
    return symbolOf(strip(value.operand), checker) === result;
  if (!ts.isBinaryExpression(value)) return false;
  const operator = value.operatorToken.kind;
  if (operator === ts.SyntaxKind.BarBarToken)
    return impliesNullish(value.left, result, checker) || impliesNullish(value.right, result, checker);
  if (operator !== ts.SyntaxKind.EqualsEqualsToken) return false;
  const left = strip(value.left);
  const right = strip(value.right);
  const isNullLiteral = (node: Expression) =>
    node.kind === ts.SyntaxKind.NullKeyword || (ts.isIdentifier(node) && node.text === 'undefined');
  return (
    (symbolOf(left, checker) === result && isNullLiteral(right)) ||
    (symbolOf(right, checker) === result && isNullLiteral(left))
  );
}

function exitsAlways(branch: Statement): boolean {
  if (ts.isReturnStatement(branch) || ts.isThrowStatement(branch)) return true;
  const last = ts.isBlock(branch) ? branch.statements.at(-1) : undefined;
  return !!last && (ts.isReturnStatement(last) || ts.isThrowStatement(last));
}

function blockExits(block: Block): boolean {
  const last = block.statements.at(-1);
  return !!last && (ts.isReturnStatement(last) || ts.isThrowStatement(last));
}

// The call, the variable that receives its result, and the statement that assigns it, when the
// result is stored by `const r = [await] call()`, `let r = ...` or a single `r = [await] call();`.
function storedResult(call: CallExpression, checker: CheckerAdapter) {
  let node: Node = call;
  let awaited = false;
  while (
    node.parent &&
    (ts.isParenthesizedExpression(node.parent) || ts.isAwaitExpression(node.parent) || ts.isAsExpression(node.parent))
  ) {
    node = node.parent;
    awaited ||= ts.isAwaitExpression(node);
  }
  const parent = node.parent;
  if (ts.isVariableDeclaration(parent) && parent.initializer === node && ts.isIdentifier(parent.name)) {
    const statement = parent.parent.parent;
    const symbol = checker.getSymbolAtLocation(parent.name);
    return symbol && ts.isVariableStatement(statement) ? { symbol, statement, awaited } : undefined;
  }
  if (
    ts.isBinaryExpression(parent) &&
    parent.right === node &&
    parent.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    ts.isIdentifier(parent.left) &&
    ts.isExpressionStatement(parent.parent)
  ) {
    const symbol = checker.getSymbolAtLocation(parent.left);
    return symbol ? { symbol, statement: parent.parent, awaited } : undefined;
  }
}

function writesTo(scope: Node, symbol: SymbolAdapter, checker: CheckerAdapter): number {
  let writes = 0;
  (function visit(node: Node): void {
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      node.operatorToken.kind <= ts.SyntaxKind.LastAssignment &&
      symbolOf(strip(node.left), checker) === symbol
    )
      writes++;
    if (ts.isVariableDeclaration(node) && node.initializer && checker.getSymbolAtLocation(node.name) === symbol)
      writes++;
    if (
      (ts.isPostfixUnaryExpression(node) ||
        (ts.isPrefixUnaryExpression(node) &&
          (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken))) &&
      symbolOf(strip(node.operand), checker) === symbol
    )
      writes++;
    ts.forEachChild(node, visit);
  })(scope);
  return writes;
}

// An `if (result == null) { ...; return }` among the statements after the assignment in its
// block, which the sink follows either inside that block or after the `try` that holds the block,
// in the same block as the `try` so that reaching the sink means the `try` ran.
function followsNullishExit(sink: Node, assignment: Statement, result: SymbolAdapter, checker: CheckerAdapter) {
  const block = assignment.parent;
  if (!ts.isBlock(block)) return false;
  const later = block.statements.slice(block.statements.indexOf(assignment) + 1);
  const exit = later.find(
    (statement): statement is IfStatement =>
      ts.isIfStatement(statement) &&
      impliesNullish(statement.expression, result, checker) &&
      exitsAlways(statement.thenStatement) &&
      statement.getEnd() <= sink.getStart(),
  );
  if (!exit) return false;
  if (sink.getStart() >= block.getStart() && sink.getEnd() <= block.getEnd()) return true;
  const tryStatement = block.parent;
  if (!ts.isTryStatement(tryStatement) || tryStatement.tryBlock !== block) return false;
  const enclosing = tryStatement.parent;
  if (!ts.isBlock(enclosing) && !ts.isSourceFile(enclosing)) return false;
  const afterTry = sink.getStart() >= tryStatement.getEnd() && sink.getEnd() <= enclosing.getEnd();
  const handlerExits = !tryStatement.catchClause || blockExits(tryStatement.catchClause.block);
  return afterTry && handlerExits;
}

function isMembershipGated(sink: Node, expression: Expression, context: SecurityRuleContext): boolean {
  const { checker } = context;
  const owner = ts.findAncestor(sink, ts.isFunctionLike);
  if (!owner || !('body' in owner) || !owner.body) return false;
  const { body } = owner;
  // A traced property read such as `req.body.tail` is its own request value that no lookup checked.
  const inputs = referencedValues(expression).filter((value) => context.taint.trace(value, 'path'));
  if (inputs.length === 0) return false;
  const summaries = functionSummaries(context.program);
  const calls: CallExpression[] = [];
  (function visit(node: Node): void {
    if (ts.isCallExpression(node) && node.getEnd() <= sink.getStart()) calls.push(node);
    if (node === body || !ts.isFunctionLike(node)) ts.forEachChild(node, visit);
  })(body);
  return inputs.every((input) => {
    const inputSymbol = ts.isIdentifier(input) ? checker.getSymbolAtLocation(input) : undefined;
    if (!inputSymbol || isReassigned(body, inputSymbol, checker)) return false;
    return calls.some((call) => {
      const summary = summaries.summaryOfCall(call);
      const keyed = summary?.memberOnlyParameters.some((index) => {
        const argument = call.arguments[index] && strip(call.arguments[index]);
        return !!argument && symbolOf(argument, checker) === inputSymbol;
      });
      const stored = keyed ? storedResult(call, checker) : undefined;
      if (!summary || !stored) return false;
      const isAsync = hasBitFlag(ts.getCombinedModifierFlags(summary.declaration), ts.ModifierFlags.Async);
      if (isAsync && !stored.awaited) return false;
      return (
        writesTo(body, stored.symbol, checker) === 1 &&
        followsNullishExit(sink, stored.statement, stored.symbol, checker)
      );
    });
  });
}

export { isMembershipGated, membershipGateReason };
