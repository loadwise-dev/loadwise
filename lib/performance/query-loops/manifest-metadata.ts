import { ts } from '../../shared/analysis/compiler.js';
import { symbolOf } from '../../shared/analysis/ast-const-references.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import type { CheckerAdapter } from '../../shared/types.js';
import type { Expression } from 'typescript';

// A manifest describes one package. Distinguish its display metadata from the
// arbitrary application records that the same installation code may also sync.
function manifestInput(value: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(value)) return false;
  const binding = symbolOf(value, checker)?.valueDeclaration;
  if (!binding || !ts.isBindingElement(binding) || binding.propertyName || binding.initializer) return false;
  const parameter = binding.parent.parent;
  if (!ts.isParameter(parameter) || !parameter.type || !ts.isTypeLiteralNode(parameter.type)) return false;
  const field = parameter.type.members.find(
    (member) => member.name && ts.isIdentifier(member.name) && member.name.text === value.text,
  );
  if (!field || !ts.isPropertySignature(field) || !field.type) return false;
  const types = ts.isUnionTypeNode(field.type)
    ? field.type.types.filter((type) => type.kind !== ts.SyntaxKind.UndefinedKeyword)
    : [field.type];
  return (
    types.length === 1 &&
    ts.isTypeReferenceNode(types[0]) &&
    ts.isIdentifier(types[0].typeName) &&
    types[0].typeName.text.endsWith('Manifest')
  );
}

export function walksManifestMetadata(items: Expression | undefined, checker: CheckerAdapter): boolean {
  if (!items) return false;
  if (ts.isCallExpression(items)) {
    return (
      ts.isIdentifier(items.expression) &&
      /(?:GalleryImage|Screenshot)Paths$/.test(items.expression.text) &&
      items.arguments.length === 1 &&
      manifestInput(items.arguments[0], checker)
    );
  }
  if (!ts.isIdentifier(items)) return false;
  const binding = checker.getSymbolAtLocation(items)?.valueDeclaration;
  if (!binding || !ts.isBindingElement(binding) || binding.initializer || binding.dotDotDotToken) return false;
  const field = binding.propertyName ?? binding.name;
  if (!ts.isIdentifier(field) || !/^(?:updates|inserts|rowsToUpdate|rowsToInsert)$/.test(field.text)) return false;
  const declaration = binding.parent.parent;
  if (!ts.isVariableDeclaration(declaration) || !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) return false;
  const plan = declaration.initializer;
  if (
    !plan ||
    !ts.isCallExpression(plan) ||
    !ts.isIdentifier(plan.expression) ||
    !/Translation.*Plan$/.test(plan.expression.text) ||
    plan.arguments.length !== 1
  )
    return false;
  const input = plan.arguments[0];
  return (
    ts.isObjectLiteralExpression(input) &&
    input.properties.every(
      (property) =>
        ts.isShorthandPropertyAssignment(property) &&
        (property.name.text === 'translations' || property.name.text === 'existingRows'),
    ) &&
    input.properties.some(
      (property) =>
        ts.isShorthandPropertyAssignment(property) &&
        property.name.text === 'translations' &&
        manifestInput(property.name, checker),
    )
  );
}
