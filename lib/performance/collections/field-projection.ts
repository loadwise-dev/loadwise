import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { ts } from '../../shared/analysis/compiler.js';
import { constInitializer, referencesOf, resolveImportedBinding } from '../../shared/analysis/ast-semantics.js';
import {
  listsProperties,
  maxBoundDepth,
  mayChangeBefore,
  unchangedConstant,
  syncCallback,
} from './collection-bindings.js';
import { enumeratedArgument } from './collection-bounds.js';
import type { CheckerAdapter, TypeAdapter } from '../../shared/types.js';
import type { CallExpression, ConditionalExpression, ElementAccessExpression, Expression, TypeNode } from 'typescript';

// TypeORM accepts a column list or a column selection object. Both describe one
// upsert target, independent of how many entities the outer map processes.
function arrayChoice(value: Expression, checker: CheckerAdapter, selector?: Expression) {
  if (!ts.isIdentifier(value)) return;
  const choice = selector ? constInitializer(value, checker) : unchangedConstant(value, checker)?.binding.initializer;
  if (selector) {
    const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
    if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
    if (
      !referencesOf(declaration.name, value.getSourceFile(), checker).every(
        (use) => use.pos >= selector.pos && use.end <= selector.end,
      )
    )
      return;
  }
  if (!choice || !ts.isConditionalExpression(choice) || !ts.isIdentifier(choice.whenTrue)) return;
  const test = choice.condition;
  if (!ts.isCallExpression(test) || test.expression.getText() !== 'Array.isArray' || !test.arguments[0]) return;
  const symbol = checker.getSymbolAtLocation(choice.whenTrue);
  if (symbol && symbol === checker.getSymbolAtLocation(test.arguments[0])) return choice;
}

export function projectsConflictPaths(call: CallExpression, input: Expression, checker: CheckerAdapter): boolean {
  const result = call.typeArguments?.[0];
  if (!result || !ts.isTypeReferenceNode(result)) return false;
  const model = resolveImportedBinding(result.typeName, checker);
  if (model?.module !== 'typeorm' || model.exported !== 'FindOptionsWhere') return false;
  const names = arrayChoice(input, checker);
  if (!names) return false;
  const keys = enumeratedArgument(names.whenFalse, checker);
  if (!keys || checker.getSymbolAtLocation(keys) !== checker.getSymbolAtLocation(names.whenTrue)) return false;
  const paths = arrayChoice(names.whenTrue, checker, names);
  return !!paths && comesFromConflictOptions(paths, checker);
}

function comesFromConflictOptions(paths: ConditionalExpression, checker: CheckerAdapter): boolean {
  const alternate = ts.skipOuterExpressions(paths.whenFalse);
  const selection =
    ts.isBinaryExpression(alternate) &&
    alternate.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken &&
    ts.isArrayLiteralExpression(alternate.right) &&
    !alternate.right.elements.length
      ? alternate.left
      : alternate;
  if (!ts.isPropertyAccessExpression(selection) || selection.name.text !== 'conflictPaths') return false;
  const parameter = checker.getSymbolAtLocation(paths.whenTrue);
  if (!parameter || parameter !== checker.getSymbolAtLocation(selection.expression)) return false;
  const declaration = parameter.valueDeclaration;
  if (!declaration || !ts.isParameter(declaration) || !declaration.type || !ts.isUnionTypeNode(declaration.type))
    return false;
  if (mayChangeBefore(parameter, declaration.parent, paths.pos, checker)) return false;
  return declaration.type.types.some((part) => {
    if (!ts.isTypeReferenceNode(part)) return false;
    const type = resolveImportedBinding(part.typeName, checker);
    return (
      type?.exported === 'UpsertOptions' &&
      (type.module === 'typeorm' || type.module === 'typeorm/repository/UpsertOptions')
    );
  });
}

// A filtered key alias keeps K or discards it with never. Arbitrary indexed values (T['id'])
// and mappings which produce new strings do not describe the source's own fields.
function filteredKeys(type: TypeAdapter, checker: CheckerAdapter): boolean {
  if (!hasBitFlag(type.flags, ts.TypeFlags.IndexedAccess)) return false;
  const declaration = type.aliasSymbol?.declarations?.find(ts.isTypeAliasDeclaration);
  if (!declaration || !ts.isIndexedAccessTypeNode(declaration.type)) return false;
  const mapping = declaration.type.objectType;
  if (!ts.isMappedTypeNode(mapping) || !mapping.type || !ts.isConditionalTypeNode(mapping.type)) return false;
  const { trueType, falseType } = mapping.type;
  return (
    falseType.kind === ts.SyntaxKind.NeverKeyword &&
    ts.isTypeReferenceNode(trueType) &&
    ts.isIdentifier(trueType.typeName) &&
    trueType.typeName.text === mapping.typeParameter.name.text &&
    selectsKeys(mapping.typeParameter.constraint, checker)
  );
}

function selectsKeys(type: TypeNode | undefined, checker: CheckerAdapter, depth = 0): boolean {
  if (!type || depth >= maxBoundDepth) return false;
  if (ts.isTypeOperatorNode(type)) return type.operator === ts.SyntaxKind.KeyOfKeyword;
  if (!ts.isTypeReferenceNode(type) || !ts.isIdentifier(type.typeName)) return false;
  if (type.typeName.text === 'Extract') return selectsKeys(type.typeArguments?.[0], checker, depth + 1);
  const alias = checker.getSymbolAtLocation(type.typeName)?.declarations?.find(ts.isTypeAliasDeclaration);
  return !!alias && selectsKeys(alias.type, checker, depth + 1);
}

export function projectsKeys(type: TypeAdapter, checker: CheckerAdapter): boolean {
  return hasBitFlag(type.flags, ts.TypeFlags.Index) || filteredKeys(type, checker);
}

// With unresolved workspace imports, keyof an imported metadata type may
// collapse to string | number | symbol. Retain the declared key source.
function declaredKeys(input: Expression, checker: CheckerAdapter) {
  if (!ts.isIdentifier(input)) return;
  const declaration = checker.getSymbolAtLocation(input)?.valueDeclaration;
  if (!declaration) return;
  if (
    ts.isVariableDeclaration(declaration) &&
    declaration.initializer &&
    ts.isAsExpression(declaration.initializer) &&
    hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)
  ) {
    const keys = declaration.initializer;
    const source = enumeratedArgument(keys.expression, checker);
    if (
      source &&
      ts.isCallExpression(keys.expression) &&
      ts.isPropertyAccessExpression(keys.expression.expression) &&
      keys.expression.expression.name.text === 'keys'
    )
      return { type: keys.type, source };
  }
  const type = parameterFieldType(input, checker);
  if (type) return { type };
}

function parameterFieldType(input: Expression, checker: CheckerAdapter) {
  if (!ts.isIdentifier(input)) return;
  const declaration = checker.getSymbolAtLocation(input)?.valueDeclaration;
  if (
    !declaration ||
    !ts.isBindingElement(declaration) ||
    declaration.propertyName ||
    !ts.isObjectBindingPattern(declaration.parent)
  )
    return;
  const parameter = declaration.parent.parent;
  if (!ts.isParameter(parameter) || !parameter.type || !ts.isTypeLiteralNode(parameter.type)) return;
  const property = parameter.type.members.find(
    (member) => member.name && ts.isIdentifier(member.name) && member.name.text === input.text,
  );
  if (property && ts.isPropertySignature(property)) return property.type;
}

export function projectsMetadata(
  call: CallExpression,
  input: Expression,
  key: Expression,
  value: Expression,
  checker: CheckerAdapter,
): boolean {
  const callback = syncCallback(call.arguments[0]);
  if (
    !callback ||
    !ts.isIdentifier(key) ||
    checker.getSymbolAtLocation(key)?.valueDeclaration !== callback.parameters[1]
  )
    return false;
  const keys = declaredKeys(input, checker);
  if (!keys || !ts.isArrayTypeNode(keys.type)) return false;
  const element = keys.type.elementType;
  if (
    !ts.isParenthesizedTypeNode(element) ||
    !ts.isTypeOperatorNode(element.type) ||
    element.type.operator !== ts.SyntaxKind.KeyOfKeyword
  )
    return false;
  const owner = element.type.type;
  if (
    !ts.isTypeReferenceNode(owner) ||
    !ts.isIdentifier(owner.typeName) ||
    !/^(?:Metadata[A-Z]\w*|\w*Metadata|\w*EntityMaps)$/.test(owner.typeName.text)
  )
    return false;
  const field = ts.isPropertyAccessExpression(value) ? value.expression : value;
  const read = fieldRead(field, checker);
  if (!read || !ts.isIdentifier(read.argumentExpression) || read.argumentExpression.text !== key.text) return false;
  if (checker.getIndexInfosOfType(checker.getTypeAtLocation(read.expression)).length) return false;
  if (keys.source)
    return (
      ts.isIdentifier(keys.source) &&
      ts.isIdentifier(read.expression) &&
      checker.getSymbolAtLocation(read.expression) === checker.getSymbolAtLocation(keys.source)
    );
  const type = parameterFieldType(read.expression, checker);
  return (
    !!type &&
    ts.isTypeReferenceNode(type) &&
    ts.isIdentifier(type.typeName) &&
    type.typeName.text === owner.typeName.text
  );
}

// Follow the value through local transforms such as serialize(normalize(source[key])).
export function fieldRead(value: Expression, checker: CheckerAdapter, depth = 0): ElementAccessExpression | undefined {
  if (depth >= maxBoundDepth) return;
  const current = ts.skipOuterExpressions(value);
  if (ts.isElementAccessExpression(current)) return current;
  if (ts.isCallExpression(current) && current.arguments.length)
    return fieldRead(current.arguments[0], checker, depth + 1);
  if (!ts.isIdentifier(current)) return;
  const binding = checker.getSymbolAtLocation(current)?.valueDeclaration;
  if (!binding || !ts.isVariableDeclaration(binding) || !binding.initializer) return;
  if (hasBitFlag(binding.parent.flags, ts.NodeFlags.Const)) return fieldRead(binding.initializer, checker, depth + 1);
}

export function projectsObject(read: ElementAccessExpression, seed: Expression, checker: CheckerAdapter): boolean {
  const source = checker.getTypeAtLocation(read.expression);
  if (!hasBitFlag(source.flags, ts.TypeFlags.TypeParameter) && !hasBitFlag(source.flags, ts.TypeFlags.IndexedAccess))
    return false;
  if (checker.getIndexInfosOfType(source).length) return false;
  // An unresolved T[K] can still be instantiated with a runtime dictionary.
  if (
    hasBitFlag(source.flags, ts.TypeFlags.IndexedAccess) &&
    (!listsProperties(source) || !source.getProperties().length)
  )
    return false;
  const initial = ts.skipOuterExpressions(seed);
  if (ts.isObjectLiteralExpression(initial)) return initial.properties.length === 0;
  if (!ts.isConditionalExpression(initial) || !ts.isIdentifier(read.expression)) return false;
  const empty = ts.skipOuterExpressions(initial.whenTrue);
  return (
    ts.isObjectLiteralExpression(empty) &&
    empty.properties.length === 0 &&
    ts.isIdentifier(initial.whenFalse) &&
    checker.getSymbolAtLocation(initial.whenFalse) === checker.getSymbolAtLocation(read.expression)
  );
}
