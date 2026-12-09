// Which function body an updater expression hands to a setter — an inline arrow, a named function, or a method the
// class really calls — and whether that body hands the same reference back. A member a subclass can override, or
// that the class assigns over, is not that body.
import { ts } from '../performance/engine/compiler.js';
import { isReassigned } from '../security/taint/guards.js';
import { isConstDeclaration } from '../shared/analysis/ast-helpers.js';
import { staticMemberName } from '../shared/analysis/ast-semantics.js';
import { declarationOf } from './signal-sources.js';
import { isAssignmentOperator } from './source-helpers.js';
import { immediatelyInvokedCall, isAnalyzableCallable, isOverridableMethod } from './signal-updater-flow.js';
import type {
  ConciseBody,
  Expression,
  MethodDeclaration,
  Node,
  PostfixUnaryExpression,
  PrefixUnaryExpression,
} from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../shared/types.js';
import type { CallableBody } from './signal-updater-flow.js';

type SignalUpdater = CallableBody;

function isIncrementOrDecrement(node: Node): node is PrefixUnaryExpression | PostfixUnaryExpression {
  if (!ts.isPrefixUnaryExpression(node) && !ts.isPostfixUnaryExpression(node)) return false;
  return node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken;
}

function isSignalUpdater(node: Node): node is SignalUpdater {
  return (
    ts.isArrowFunction(node) ||
    ts.isFunctionExpression(node) ||
    ts.isFunctionDeclaration(node) ||
    ts.isMethodDeclaration(node)
  );
}

// A `const` or a `let` never written again still stands for the value it was initialized with.
function unwrapStableAlias(expression: Expression, checker: CheckerAdapter): Expression {
  const sourceFile = expression.getSourceFile();
  const seen = new Set<Node>();
  let current = ts.skipOuterExpressions(expression);
  while (ts.isIdentifier(current)) {
    const symbol = checker.getSymbolAtLocation(current);
    const declaration = symbol?.valueDeclaration;
    if (!declaration || declaration.getSourceFile() !== sourceFile || seen.has(declaration)) break;
    seen.add(declaration);
    if (
      ts.isVariableDeclaration(declaration) &&
      declaration.initializer &&
      (isConstDeclaration(declaration) || (symbol && !isReassigned(sourceFile, symbol, checker)))
    ) {
      current = ts.skipOuterExpressions(declaration.initializer);
      continue;
    }
    break;
  }
  return current;
}

// `this.append = (previous) => [...]`, `this['append'] = …` and the same through a stable alias of `this` all
// replace the method the class declares, so the declaration no longer says what the updater returns. A subclass can
// also override any member that is not private.
function isStableMethod(declaration: MethodDeclaration, checker: CheckerAdapter): boolean {
  if (isOverridableMethod(declaration)) return false;
  const owner = declaration.parent;
  if (!ts.isClassLike(owner) || !ts.isIdentifier(declaration.name)) return false;
  const name = declaration.name.text;
  let assigned = false;
  const visit = (node: Node): void => {
    if (assigned) return;
    const target =
      ts.isBinaryExpression(node) && isAssignmentOperator(node.operatorToken.kind)
        ? ts.skipOuterExpressions(node.left)
        : undefined;
    if (
      target &&
      (ts.isPropertyAccessExpression(target) || ts.isElementAccessExpression(target)) &&
      staticMemberName(target) === name &&
      unwrapStableAlias(target.expression, checker).kind === ts.SyntaxKind.ThisKeyword
    ) {
      assigned = true;
      return;
    }
    ts.forEachChild(node, visit);
  };
  ts.forEachChild(owner, visit);
  return !assigned;
}

function resolveCallable(expression: Expression, checker: CheckerAdapter): CallableBody | undefined {
  const value = unwrapStableAlias(expression, checker);
  if (isSignalUpdater(value)) return value.body ? value : undefined;
  if (ts.isIdentifier(value)) {
    const symbol = checker.getSymbolAtLocation(value);
    const declaration = symbol?.valueDeclaration;
    if (
      declaration?.getSourceFile() === value.getSourceFile() &&
      symbol &&
      ts.isFunctionDeclaration(declaration) &&
      declaration.body &&
      !isReassigned(value.getSourceFile(), symbol, checker)
    ) {
      return declaration;
    }
  }
  if (ts.isPropertyAccessExpression(value) && value.expression.kind === ts.SyntaxKind.ThisKeyword) {
    const declaration = declarationOf(value.name, checker);
    if (
      declaration?.getSourceFile() === value.getSourceFile() &&
      ts.isMethodDeclaration(declaration) &&
      declaration.body &&
      isStableMethod(declaration, checker)
    )
      return declaration;
  }
}

function resolveUpdater(argument: Expression, checker: CheckerAdapter): SignalUpdater | undefined {
  const callable = resolveCallable(argument, checker);
  return callable && isSignalUpdater(callable) ? callable : undefined;
}

// A concise body is the parameter itself, or every `return` hands it back and the block ends with one.
function returnsParameter(body: ConciseBody, parameter: Node, checker: CheckerAdapter): boolean {
  const isParameter = (value: Expression) => {
    const name = ts.skipOuterExpressions(value);
    return ts.isIdentifier(name) && declarationOf(name, checker) === parameter;
  };
  if (!ts.isBlock(body)) return isParameter(body);
  const last = body.statements.at(-1);
  if (!last || !ts.isReturnStatement(last)) return false;
  let same = true;
  const visit = (node: Node): void => {
    if (ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node)) {
      same &&= node.expression !== undefined && isParameter(node.expression);
    }
    ts.forEachChild(node, visit);
  };
  ts.forEachChild(body, visit);
  return same;
}

// The symbols the body calls by name, so a nested helper can be told apart from a closure that is never invoked.
function calledSymbols(body: Node, checker: CheckerAdapter): Set<unknown> {
  const called = new Set<unknown>();
  const visit = (node: Node): void => {
    if (ts.isCallExpression(node)) {
      const callee = checker.getSymbolAtLocation(ts.skipOuterExpressions(node.expression));
      if (callee) called.add(callee);
    }
    ts.forEachChild(node, visit);
  };
  ts.forEachChild(body, visit);
  return called;
}

// An immediately invoked function, or a named one the body calls, runs while the updater runs.
function runsSynchronously(node: Node, called: Set<unknown>, checker: CheckerAdapter): boolean {
  if (immediatelyInvokedCall(node)) return true;
  const name = ts.isFunctionDeclaration(node)
    ? node.name
    : ts.isVariableDeclaration(node.parent) && ts.isIdentifier(node.parent.name)
      ? node.parent.name
      : undefined;
  return Boolean(name && called.has(checker.getSymbolAtLocation(name)));
}

function isParameterReassignedInBody(body: Node, symbol: SymbolAdapter, checker: CheckerAdapter): boolean {
  let reassigned = false;
  const called = calledSymbols(body, checker);
  const walk = (node: Node): void => {
    if (reassigned) return;
    if (node !== body && ts.isFunctionLike(node)) {
      // A nested function that runs when the updater runs can still assign the parameter it closes over; one that
      // is never called cannot.
      if (!runsSynchronously(node, called, checker)) return;
      ts.forEachChild(node, walk);
      return;
    }
    if (ts.isIdentifier(node) && node.text === symbol.name && ts.isAssignmentTarget(node)) {
      const assigned = ts.isShorthandPropertyAssignment(node.parent)
        ? checker.getShorthandAssignmentValueSymbol(node.parent)
        : checker.getSymbolAtLocation(node);
      if (assigned === symbol) reassigned = true;
      return;
    }
    if (
      ts.isBinaryExpression(node) &&
      isAssignmentOperator(node.operatorToken.kind) &&
      ts.isIdentifier(ts.skipOuterExpressions(node.left)) &&
      checker.getSymbolAtLocation(ts.skipOuterExpressions(node.left)) === symbol
    ) {
      reassigned = true;
      return;
    }
    if (
      isIncrementOrDecrement(node) &&
      ts.isIdentifier(ts.skipOuterExpressions(node.operand)) &&
      checker.getSymbolAtLocation(ts.skipOuterExpressions(node.operand)) === symbol
    ) {
      reassigned = true;
    }
    ts.forEachChild(node, walk);
  };
  walk(body);
  return reassigned;
}

// The parameter an updater hands straight back, which the setter's reference comparison then sees as no change.
function sameValueUpdater(updater: SignalUpdater | undefined, checker: CheckerAdapter) {
  if (!updater?.body || !isAnalyzableCallable(updater)) return;
  const parameter = updater.parameters[0];
  if (!parameter || !ts.isIdentifier(parameter.name) || parameter.dotDotDotToken) return;
  const symbol = checker.getSymbolAtLocation(parameter.name);
  if (
    symbol &&
    returnsParameter(updater.body, parameter, checker) &&
    !isParameterReassignedInBody(updater.body, symbol, checker)
  )
    return parameter;
}

export { isIncrementOrDecrement, resolveCallable, resolveUpdater, sameValueUpdater, unwrapStableAlias };
