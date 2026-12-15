// Reference and single-use local-const resolution shared across rules.
import { ts } from './compiler.js';
import type { Expression, Identifier, Node, VariableDeclaration } from 'typescript';
import type { CheckerAdapter } from '../types.js';

const maxSingleUseDepth = 8;

// Parentheses, `as`, `satisfies`, `!` and `<T>x`. `await` stays: it changes the value.
function unwrapExpression(expression: Expression): Expression;
function unwrapExpression(expression: Expression | undefined): Expression | undefined;
function unwrapExpression(expression: Node): Node;
function unwrapExpression(expression: Node | undefined): Node | undefined;
function unwrapExpression(expression: Node | undefined): Node | undefined {
  return expression && ts.skipOuterExpressions(expression);
}

function outermostExpression(expression: Expression): Expression;
function outermostExpression(expression: Node): Node;
function outermostExpression(expression: Node): Node {
  while (ts.isOuterExpression(expression.parent) && expression.parent.expression === expression) {
    expression = expression.parent;
  }
  return expression;
}

// The identifier names a property here, not a variable, so it never refers to a global.
function isPropertyNamePosition(node: Identifier): boolean {
  const parent = node.parent;
  return (
    (ts.isPropertyAccessExpression(parent) && parent.name === node) ||
    (ts.isQualifiedName(parent) && parent.right === node) ||
    (ts.isBindingElement(parent) && parent.propertyName === node)
  );
}

function symbolOf(identifier: Identifier, checker: CheckerAdapter) {
  const parent = identifier.parent;
  return ts.isShorthandPropertyAssignment(parent) && parent.name === identifier
    ? checker.getShorthandAssignmentValueSymbol(parent)
    : checker.getSymbolAtLocation(identifier);
}

function constInitializer(identifier: Identifier, checker: CheckerAdapter): Expression | undefined {
  const declaration = symbolOf(identifier, checker)?.declarations?.[0];
  if (
    declaration &&
    ts.isVariableDeclaration(declaration) &&
    declaration.parent.flags & ts.NodeFlags.Const &&
    declaration.initializer
  )
    return unwrapExpression(declaration.initializer);
}

// Cache syntax only so a watch build that reuses the tree with a new checker sees current symbols.
const scopeIdentifiers = new WeakMap<Node, Map<string, Identifier[]>>();

function identifiersByName(scope: Node): Map<string, Identifier[]> {
  const known = scopeIdentifiers.get(scope);
  if (known) return known;
  const byName = new Map<string, Identifier[]>();
  function visit(node: Node): void {
    if (ts.isIdentifier(node)) {
      const sameName = byName.get(node.text);
      if (sameName) sameName.push(node);
      else byName.set(node.text, [node]);
    }
    ts.forEachChild(node, visit);
  }
  visit(scope);
  scopeIdentifiers.set(scope, byName);
  return byName;
}

function isTypeOnlyReference(reference: Identifier): boolean {
  for (let node: Node | undefined = reference.parent; node; node = node.parent) {
    if (ts.isTypeQueryNode(node)) return true;
    if (ts.isExpressionWithTypeArguments(node)) {
      // Instantiation expressions (`fn<T>`) and class `extends` clauses are runtime references.
      if (
        ts.isHeritageClause(node.parent) &&
        (node.parent.token === ts.SyntaxKind.ImplementsKeyword || !ts.isClassLike(node.parent.parent))
      ) {
        return true;
      }
      continue;
    }
    if (ts.isTypeNode(node)) return true;
    if (ts.isBlock(node) || ts.isSourceFile(node)) return false;
  }
  return false;
}

function referenceSymbol(reference: Identifier, checker: CheckerAdapter) {
  const specifier = reference.parent;
  if (!ts.isExportSpecifier(specifier)) return symbolOf(reference, checker);
  if (specifier.propertyName && specifier.propertyName !== reference) return;
  const statement = specifier.parent.parent;
  if (specifier.isTypeOnly || statement.isTypeOnly || statement.moduleSpecifier) return;
  const exported = checker.getSymbolAtLocation(specifier.name);
  return exported && exported.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(exported) : exported;
}

// A local const object or array can still change through another reference or a module export.
function singleUseConstValue(
  expression: Expression,
  checker: CheckerAdapter,
  seen = new Set<VariableDeclaration>(),
): Expression | undefined {
  const value = unwrapExpression(expression);
  if (!ts.isIdentifier(value)) return value;
  const symbol = symbolOf(value, checker);
  const declaration = symbol?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    declaration.getSourceFile() !== value.getSourceFile() ||
    seen.has(declaration) ||
    seen.size >= maxSingleUseDepth
  )
    return;
  const initializer = constInitializer(value, checker);
  if (!initializer || (ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export) !== 0) return;
  const references = identifiersByName(value.getSourceFile()).get(value.text) ?? [];
  if (
    references.some(
      (reference) =>
        reference !== value &&
        reference !== declaration.name &&
        !isTypeOnlyReference(reference) &&
        referenceSymbol(reference, checker) === symbol,
    )
  )
    return;
  seen.add(declaration);
  return singleUseConstValue(initializer, checker, seen);
}

export {
  constInitializer,
  identifiersByName,
  isPropertyNamePosition,
  isTypeOnlyReference,
  outermostExpression,
  referenceSymbol,
  singleUseConstValue,
  symbolOf,
  unwrapExpression,
};
