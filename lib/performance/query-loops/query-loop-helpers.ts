import { ts, isDefaultLibrary } from '../../shared/analysis/compiler.js';
import { symbolOf } from '../../shared/analysis/ast-const-references.js';
import type { Expression, Identifier, Node } from 'typescript';
import type { CheckerAdapter, TypeAdapter } from '../../shared/types.js';

function readProperty(object: Expression | undefined, name: string): Expression | undefined {
  if (!object || !ts.isObjectLiteralExpression(object)) return;
  for (let index = object.properties.length - 1; index >= 0; index--) {
    const property = object.properties[index];
    if (!property.name || ts.isComputedPropertyName(property.name)) return;
    if (property.name.text !== name) continue;
    if (ts.isShorthandPropertyAssignment(property)) return property.name;
    return ts.isPropertyAssignment(property) ? property.initializer : undefined;
  }
}

function sameBinding(left: Node, right: Node, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(left) || !ts.isIdentifier(right) || left.text !== right.text) return false;
  const declaration = symbolOf(left, checker)?.valueDeclaration;
  return !!declaration && declaration === symbolOf(right, checker)?.valueDeclaration;
}

function localInitializer(identifier: Identifier, owner: Node, checker: CheckerAdapter): Expression | undefined {
  const declaration = symbolOf(identifier, checker)?.valueDeclaration;
  if (
    declaration &&
    ts.isVariableDeclaration(declaration) &&
    declaration.parent.flags & ts.NodeFlags.Const &&
    declaration.getSourceFile() === owner.getSourceFile() &&
    declaration.pos >= owner.pos &&
    declaration.end <= owner.end
  ) {
    return declaration.initializer;
  }
}

function fixedBatchSize(expression: Expression | undefined, checker: CheckerAdapter): number | undefined {
  if (!expression) return;
  if (ts.isIdentifier(expression)) {
    const declaration = checker.getSymbolAtLocation(expression)?.valueDeclaration;
    if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
      return;
    expression = declaration.initializer;
  }
  if (expression && ts.isNumericLiteral(expression) && Number(expression.text) > 1) return Number(expression.text);
}

// The standard library's Array or ReadonlyArray, not a project type that borrows the name.
function isArrayType(type: TypeAdapter, checker: CheckerAdapter): boolean {
  const symbol = type.getSymbol();
  return (
    (symbol?.name === 'Array' || symbol?.name === 'ReadonlyArray') &&
    !!symbol.declarations?.some((declaration) => isDefaultLibrary(checker, declaration.getSourceFile()))
  );
}

export { fixedBatchSize, isArrayType, localInitializer, readProperty, sameBinding };
