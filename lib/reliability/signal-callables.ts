// Which function body an updater expression hands to a setter: an inline arrow, a named function, or a method the
// class really calls. A member a subclass can override, or that the class assigns over, is not that body.
import { ts } from '../performance/engine/compiler.js';
import { isReassigned } from '../security/taint/guards.js';
import { isConstDeclaration } from '../shared/analysis/ast-helpers.js';
import { declarationOf } from './signal-sources.js';
import { isAssignmentOperator } from './source-helpers.js';
import { isOverridableMethod } from './signal-updater-flow.js';
import type { Expression, MethodDeclaration, Node } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';
import type { CallableBody } from './signal-updater-flow.js';

type SignalUpdater = CallableBody;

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

// `this.append = (previous) => [...]` replaces the method the class declares, so the declaration no longer says what
// the updater returns. A subclass can also override any member that is not private or static.
function isStableMethod(declaration: MethodDeclaration, checker: CheckerAdapter): boolean {
  if (isOverridableMethod(declaration)) return false;
  const owner = declaration.parent;
  if (!ts.isClassLike(owner) || !ts.isIdentifier(declaration.name)) return false;
  let assigned = false;
  const visit = (node: Node): void => {
    if (assigned) return;
    const target =
      ts.isBinaryExpression(node) && isAssignmentOperator(node.operatorToken.kind)
        ? ts.skipOuterExpressions(node.left)
        : undefined;
    if (
      target &&
      ts.isPropertyAccessExpression(target) &&
      target.expression.kind === ts.SyntaxKind.ThisKeyword &&
      declarationOf(target.name, checker) === declaration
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

export { resolveCallable, resolveUpdater, unwrapStableAlias };
