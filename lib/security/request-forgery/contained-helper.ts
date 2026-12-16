// A path from a same-file helper that returns null outside the base directory: every non-nullish
// return is contained, and the caller checks the result before using it.
import { ts } from '../../shared/analysis/compiler.js';
import { staticNullish } from '../../shared/analysis/ast-semantics.js';
import { isProjectSource } from '../taint/summaries.js';
import { isGuardedByCondition, isReassigned } from '../taint/guards.js';
import { constantDeclaration, hasRelativeBoundary, isContainedPath, pathCall, sameValue, strip } from './shared.js';
import type { CallExpression, Expression, FunctionLikeDeclaration, Node, ReturnStatement } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

function helperDeclaration(call: CallExpression, context: SecurityRuleContext): FunctionLikeDeclaration | undefined {
  const callee = strip(call.expression);
  const name = ts.isIdentifier(callee) ? callee : ts.isPropertyAccessExpression(callee) ? callee.name : undefined;
  const thisReceiver = ts.isPropertyAccessExpression(callee) && callee.expression.kind === ts.SyntaxKind.ThisKeyword;
  if (!name || (ts.isPropertyAccessExpression(callee) && !thisReceiver)) return;
  const declaration = context.checker.getSymbolAtLocation(name)?.valueDeclaration;
  const isHelper = declaration && (ts.isFunctionDeclaration(declaration) || ts.isMethodDeclaration(declaration));
  if (!isHelper || !declaration.body || declaration.getSourceFile() !== call.getSourceFile()) return;
  return declaration;
}

function returnStatements(body: Node): ReturnStatement[] {
  const returns: ReturnStatement[] = [];
  (function visit(node: Node): void {
    if (ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node)) returns.push(node);
    ts.forEachChild(node, visit);
  })(body);
  return returns;
}

function isNullishReturn(statement: ReturnStatement, context: SecurityRuleContext) {
  return !statement.expression || staticNullish(statement.expression, context.checker) === true;
}

// Every non-nullish return is contained, and there is at least one.
function returnsOnlyContainedPaths(helper: FunctionLikeDeclaration, context: SecurityRuleContext) {
  if (!helper.body) return false;
  const values = returnStatements(helper.body).filter((statement) => !isNullishReturn(statement, context));
  return (
    values.length > 0 &&
    values.every((statement) => statement.expression && isContainedPath(statement, statement.expression, context))
  );
}

function isNullCheckOf(condition: Expression, truth: boolean, variable: Expression, context: SecurityRuleContext) {
  const subject = context.checker.getSymbolAtLocation(variable);
  const sameSubject = (node: Expression) => {
    const value = strip(node);
    return ts.isIdentifier(value) && context.checker.getSymbolAtLocation(value) === subject;
  };
  if (sameSubject(condition)) return truth;
  if (!ts.isBinaryExpression(condition)) return false;
  const operator = condition.operatorToken.kind;
  const notEqual =
    operator === ts.SyntaxKind.ExclamationEqualsToken || operator === ts.SyntaxKind.ExclamationEqualsEqualsToken;
  const equal = operator === ts.SyntaxKind.EqualsEqualsToken || operator === ts.SyntaxKind.EqualsEqualsEqualsToken;
  if (!notEqual && !equal) return false;
  const nullSide =
    (sameSubject(condition.left) && condition.right) || (sameSubject(condition.right) && condition.left) || undefined;
  return nullSide !== undefined && staticNullish(nullSide, context.checker) === true && truth === notEqual;
}

// `const filePath = this.resolveStoragePath(key); if (!filePath) return null; readFile(filePath)`.
function isContainedByHelper(sink: Node, argument: Expression, context: SecurityRuleContext): boolean {
  const variable = strip(argument);
  if (!ts.isIdentifier(variable)) return false;
  const declaration = context.checker.getSymbolAtLocation(variable)?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)
  )
    return false;
  const initializer = strip(declaration.initializer);
  if (!initializer || !ts.isCallExpression(initializer)) return false;
  const helper = helperDeclaration(initializer, context);
  if (!helper || !returnsOnlyContainedPaths(helper, context)) return false;
  return isGuardedByCondition(sink, (condition, truth) => isNullCheckOf(condition, truth, variable, context));
}

// A method can normalize a path in several branches and then check the final value.
// Require the comparison, rejecting guard and sole return to be adjacent.
function rejectsOutsideRoot(call: CallExpression, context: SecurityRuleContext) {
  const { checker } = context;
  const helper = checker.getResolvedSignature(call)?.declaration;
  if (!helper || !ts.isMethodDeclaration(helper) || !helper.body || !isProjectSource(helper.getSourceFile()))
    return false;
  if (
    ts.getDecorators(helper)?.length ||
    helper.asteriskToken ||
    helper.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)
  )
    return false;
  const [comparison, guard, result] = helper.body.statements.slice(-3);
  if (!comparison || !ts.isVariableStatement(comparison) || !ts.isIfStatement(guard) || !ts.isReturnStatement(result))
    return false;
  if (returnStatements(helper.body).length !== 1 || !result.expression || !ts.isIdentifier(result.expression))
    return false;
  const target = checker.getSymbolAtLocation(result.expression);
  if (
    !target ||
    !target.valueDeclaration ||
    !ts.isVariableDeclaration(target.valueDeclaration) ||
    target.valueDeclaration.parent.parent.parent !== helper.body ||
    isReassigned(guard, target, checker)
  )
    return false;
  const [relative] = comparison.declarationList.declarations;
  if (
    comparison.declarationList.declarations.length !== 1 ||
    !ts.isIdentifier(relative.name) ||
    !constantDeclaration(relative.name, checker)
  )
    return false;
  const initializer = relative.initializer;
  if (!pathCall(initializer, 'relative', context) || !sameValue(initializer.arguments[1], result.expression, checker))
    return false;
  const root = initializer.arguments[0];
  if (!root || !ts.isIdentifier(root)) return false;
  const resolved = constantDeclaration(root, checker)?.initializer;
  if (!pathCall(resolved, 'resolve', context) || resolved.arguments.length !== 1) return false;
  const base = resolved.arguments[0];
  if (
    !(ts.isStringLiteralLike(base) && base.text) &&
    !(ts.isPropertyAccessExpression(base) && base.expression.kind === ts.SyntaxKind.ThisKeyword)
  )
    return false;
  const relativeName = relative.name;
  return hasRelativeBoundary(result, (value) => sameValue(value, relativeName, checker), context);
}

// An inherited validator may be overridden, so keep this case available for review.
function checkedHelperReason(sink: Node, argument: Expression, context: SecurityRuleContext) {
  const { checker } = context;
  if (!ts.isIdentifier(argument)) return;
  const symbol = checker.getSymbolAtLocation(argument);
  const declaration = symbol?.valueDeclaration;
  if (
    !symbol ||
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    declaration.initializer ||
    !ts.isIdentifier(declaration.name)
  )
    return;
  const statement = declaration.parent.parent;
  if (!ts.isVariableStatement(statement) || !ts.isBlock(statement.parent)) return;
  const block = statement.parent;
  const index = block.statements.indexOf(statement);
  const attempt = block.statements[index + 1];
  const use = block.statements[index + 2];
  if (
    !attempt ||
    !ts.isTryStatement(attempt) ||
    !attempt.catchClause ||
    attempt.finallyBlock ||
    !use ||
    sink.pos < use.pos ||
    sink.end > use.end
  )
    return;
  const exit = attempt.catchClause.block.statements.at(-1);
  if (!exit || !(ts.isReturnStatement(exit) || ts.isThrowStatement(exit))) return;
  const [write] = attempt.tryBlock.statements;
  if (!write || attempt.tryBlock.statements.length !== 1 || !ts.isExpressionStatement(write)) return;
  const assignment = write.expression;
  if (
    !ts.isBinaryExpression(assignment) ||
    assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
    !sameValue(assignment.left, argument, checker) ||
    !ts.isCallExpression(assignment.right)
  )
    return;
  if (block.statements.some((candidate) => candidate !== attempt && isReassigned(candidate, symbol, checker))) return;
  if (rejectsOutsideRoot(assignment.right, context))
    return 'The helper checks the returned path against a resolved root and its caller exits on failure. Confirm the root and active implementation.';
}

export { checkedHelperReason, isContainedByHelper };
