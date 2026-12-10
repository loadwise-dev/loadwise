// A path from a same-file helper that returns null outside the base directory: every non-nullish
// return is contained, and the caller checks the result before using it.
import { ts } from '../../performance/engine/compiler.js';
import { staticNullish } from '../../shared/analysis/ast-semantics.js';
import { isGuardedByCondition } from '../taint/guards.js';
import { isContainedPath, strip } from './shared.js';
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

export { isContainedByHelper };
