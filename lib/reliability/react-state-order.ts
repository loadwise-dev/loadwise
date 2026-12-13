// Which parts of a function run, in what order, and what may stop evaluation.
import { ts } from '../shared/analysis/compiler.js';
import { immediateInvocation, neverEvaluatesRight, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { finishesAfterSingleForEachCallback, memberSymbol, outermostWrapper } from './callback-completion.js';
import { readsGetter } from './react-state-aliases.js';
import { isLoopStatement, isStableBinding, mayThrow } from './react-state-setter.js';
import { isAccess, isAssignmentOperator } from './source-helpers.js';
import type { CallExpression, Expression, NewExpression, Node } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

// Whether evaluating `node` takes a value apart, as in `const { size } = value` or `[first] = list`.
function destructures(node: Node): boolean {
  if (ts.isFunctionLike(node)) return false;
  if (ts.isVariableDeclaration(node) && !ts.isIdentifier(node.name)) return true;
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
    const target = node.left;
    if (ts.isObjectLiteralExpression(target) || ts.isArrayLiteralExpression(target)) return true;
  }
  return Boolean(ts.forEachChild(node, (child) => destructures(child) || undefined));
}

// The receiver and key of a plain assignment are evaluated, but the target property's value is not read.
function isSimpleAssignmentTarget(node: Node): boolean {
  const target = outermostWrapper(node);
  const assignment = target.parent;
  return (
    ts.isBinaryExpression(assignment) &&
    assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    assignment.left === target
  );
}

function invokesPropertySetter(node: Node, checker: CheckerAdapter): boolean {
  if (!ts.isBinaryExpression(node) || !isAssignmentOperator(node.operatorToken.kind)) return false;
  const target = unwrapExpression(node.left);
  if (!isAccess(target)) return false;
  return memberSymbol(target, checker)?.declarations?.some(ts.isSetAccessorDeclaration) ?? false;
}

function mayThrowAfterEvaluation(node: Node, checker: CheckerAdapter): boolean {
  return mayThrow(node) && !finishesAfterSingleForEachCallback(node, checker);
}

// Whether an operation reads a getter or evaluates an operand that can throw before the operation takes effect.
function settlementMayThrowBeforeEffect(
  operation: Node,
  checker: CheckerAdapter,
  evaluate: (operand: Expression) => boolean,
): boolean {
  if (isAccess(operation) && readsGetter(operation, checker)) return true;
  const reaches = (operand: Node): true | undefined => {
    if (ts.isFunctionLike(operand)) return;
    if (ts.isBinaryExpression(operand) && neverEvaluatesRight(operand, checker)) return reaches(operand.left);
    return (
      mayThrow(operand) ||
      invokesPropertySetter(operand, checker) ||
      (isAccess(operand) && !isSimpleAssignmentTarget(operand) && readsGetter(operand, checker)) ||
      ts.forEachChild(operand, reaches)
    );
  };
  // These operands run in sequence, so an earlier effect survives even if the next operand throws.
  if (ts.isBinaryExpression(operation)) {
    if (neverEvaluatesRight(operation, checker)) return !evaluate(operation.left);
    if (operation.operatorToken.kind === ts.SyntaxKind.CommaToken)
      return !evaluate(operation.left) || !evaluate(operation.right);
    if (operation.operatorToken.kind === ts.SyntaxKind.EqualsToken)
      return Boolean(reaches(operation.left)) || !evaluate(operation.right);
  }
  return Boolean(ts.forEachChild(operation, reaches));
}

function isShortCircuit(operator: number): boolean {
  return (
    operator === ts.SyntaxKind.AmpersandAmpersandToken ||
    operator === ts.SyntaxKind.BarBarToken ||
    operator === ts.SyntaxKind.QuestionQuestionToken ||
    operator === ts.SyntaxKind.AmpersandAmpersandEqualsToken ||
    operator === ts.SyntaxKind.BarBarEqualsToken ||
    operator === ts.SyntaxKind.QuestionQuestionEqualsToken
  );
}

// Whether the code around `node` can carry on without having run all of it, such as the right side of `&&`. The arms
// of `if` and `?:`, loop bodies, labels, `switch` and `try` follow the paths through them instead.
function mayBeSkipped(node: Node): boolean {
  // The only functions walked are callbacks and awaited invocations.
  if (ts.isFunctionLike(node)) return true;
  const parent = node.parent;
  if (ts.isForStatement(parent)) return node === parent.incrementor;
  if (ts.isBinaryExpression(parent)) return node === parent.right && isShortCircuit(parent.operatorToken.kind);
  // Arguments of `log?.(...)` do not run when there is nothing to call.
  if (!ts.isCallExpression(parent) || !(parent.flags & ts.NodeFlags.OptionalChain)) return false;
  return node !== parent.expression;
}

// A function written in a call runs only once the callee and every argument have been evaluated.
function forEachOperand(call: CallExpression, walk: (child: Node) => void) {
  const operands = [call.expression, ...call.arguments];
  const isFunction = (operand: Expression) => ts.isFunctionLike(unwrapExpression(operand));
  for (const operand of operands) if (!isFunction(operand)) walk(operand);
  for (const operand of operands) if (isFunction(operand)) walk(operand);
}

function localInstanceFieldInitializers(node: NewExpression, checker: CheckerAdapter): Expression[] {
  const name = unwrapExpression(node.expression);
  if (!ts.isIdentifier(name)) return [];
  const declaration = checker.getSymbolAtLocation(name)?.declarations?.[0];
  if (!declaration || !ts.isClassDeclaration(declaration) || !ts.isBlock(declaration.parent)) return [];
  if (declaration.end > node.pos || declaration.heritageClauses?.length || declaration.modifiers?.length) return [];
  const statement = ts.findAncestor(node, (ancestor) =>
    ancestor.parent === declaration.parent ? true : ts.isFunctionLike(ancestor) ? 'quit' : false,
  );
  if (!statement || !isStableBinding(name, checker)) return [];
  if (
    declaration.members.some(
      (member) =>
        ts.isConstructorDeclaration(member) || (ts.canHaveModifiers(member) && member.modifiers?.some(ts.isDecorator)),
    )
  )
    return [];
  return declaration.members.flatMap((member) =>
    ts.isPropertyDeclaration(member) &&
    member.initializer &&
    !(ts.getCombinedModifierFlags(member) & ts.ModifierFlags.Static)
      ? [member.initializer]
      : [],
  );
}

// A `for` increment runs after the body, although it is written before it.
function forEachInRunningOrder(node: Node, walk: (child: Node) => void, checker: CheckerAdapter) {
  if (ts.isBinaryExpression(node) && neverEvaluatesRight(node, checker)) {
    walk(node.left);
    return;
  }
  if (ts.isCallExpression(node)) {
    forEachOperand(node, walk);
    return;
  }
  if (ts.isPropertyDeclaration(node) && !(ts.getCombinedModifierFlags(node) & ts.ModifierFlags.Static)) {
    ts.forEachChild(node, (child) => {
      if (child !== node.initializer || immediateInvocation(node.parent)) walk(child);
    });
    return;
  }
  if (!ts.isForStatement(node)) {
    ts.forEachChild(node, walk);
    if (ts.isNewExpression(node))
      for (const initializer of localInstanceFieldInitializers(node, checker)) walk(initializer);
    return;
  }
  for (const part of [node.initializer, node.condition, node.statement, node.incrementor]) if (part) walk(part);
}

interface ExclusiveBranches {
  condition: Expression;
  first: Node;
  second: Node | undefined;
}

function exclusiveBranches(node: Node): ExclusiveBranches | undefined {
  if (ts.isIfStatement(node))
    return { condition: node.expression, first: node.thenStatement, second: node.elseStatement };
  if (ts.isConditionalExpression(node))
    return { condition: node.condition, first: node.whenTrue, second: node.whenFalse };
}

// `ready` or `!ready`, where `ready` keeps one value for as long as `root` runs.
interface Guard {
  symbol: object;
  isNegated: boolean;
}

function guardOf(condition: Expression, root: Node, checker: CheckerAdapter): Guard | undefined {
  const expression = unwrapExpression(condition);
  const isNegated = ts.isPrefixUnaryExpression(expression) && expression.operator === ts.SyntaxKind.ExclamationToken;
  const operand = isNegated ? unwrapExpression(expression.operand) : expression;
  if (!ts.isIdentifier(operand) || !isStableBinding(operand, checker)) return;
  const symbol = checker.getSymbolAtLocation(operand);
  const declaration = symbol?.declarations?.[0];
  if (!symbol || !declaration) return;
  // A binding made inside a loop or callback of `root` is a new one on each run of it.
  const isInRoot = root.pos <= declaration.pos && declaration.end <= root.end;
  const repeats =
    isInRoot &&
    ts.findAncestor(declaration.parent, (node) =>
      node === root ? 'quit' : isLoopStatement(node) || ts.isFunctionLike(node),
    );
  return repeats ? undefined : { symbol, isNegated };
}

// Whether `node` is written after `statement` in the same list, so that it runs only once `statement` has completed.
function followsInSameList(node: Node, statement: Node): boolean {
  const list = statement.parent;
  const isList = ts.isBlock(list) || ts.isCaseClause(list) || ts.isDefaultClause(list);
  return isList && statement.end <= node.pos && node.end <= list.end;
}

export {
  destructures,
  exclusiveBranches,
  followsInSameList,
  forEachInRunningOrder,
  guardOf,
  invokesPropertySetter,
  mayBeSkipped,
  mayThrowAfterEvaluation,
  settlementMayThrowBeforeEffect,
};
export type { ExclusiveBranches };
