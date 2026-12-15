import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { referencesOf, resolveImportedBinding, singleUseConstValue } from '../../shared/analysis/ast-semantics.js';
import { isStandardArrayCall } from './repeated.js';
import { enumeratedArgument } from './collection-bounds.js';
import { fallbackOperators, typeParts } from './collection-bindings.js';
import type { Expression } from 'typescript';
import type { CheckerAdapter, TypeAdapter } from '../../shared/types.js';

const schemaReason =
  'Combines field declarations for one schema. Review the copy cost if schemas are generated from data or contain many fields.';
const configurationReason =
  'Builds a map from declared configuration entries. Review the copy cost if the configuration is large or grows with runtime data.';

function arrayElement(type: TypeAdapter, checker: CheckerAdapter): TypeAdapter | undefined {
  if (checker.isArrayType(type)) return checker.getTypeArguments(type)[0];
}

function hasFields(type: TypeAdapter, fields: string[]): boolean {
  return fields.every((field) => type.getProperty(field));
}

// A nested schema declares its own fields, relations and children of the same type.
function nestedFields(input: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(input)) return false;
  const element = arrayElement(checker.getTypeAtLocation(input), checker);
  if (!element || !hasFields(element, ['columns', 'relations', 'propertyName', 'propertyPath'])) return false;
  const children = element.getProperty(input.name.text)?.valueDeclaration;
  if (!children || !ts.isPropertyDeclaration(children)) return false;
  const nested = arrayElement(checker.getTypeAtLocation(children), checker);
  const fieldType = element.getSymbol();
  return (
    !!fieldType &&
    nested?.getSymbol() === fieldType &&
    hasFields(checker.getTypeAtLocation(input.expression), ['columns', 'relations'])
  );
}

// The constraint accepts either a declared list of names or a selector callback.
function localFieldSelection(paths: Expression, checker: CheckerAdapter): boolean {
  const condition = ts.findAncestor(paths, ts.isIfStatement);
  if (!condition) return false;
  const guard = condition.expression;
  if (!ts.isPropertyAccessExpression(guard) || guard.expression.kind !== ts.SyntaxKind.ThisKeyword) return false;
  const declaration = checker.getSymbolAtLocation(paths)?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    ts.findAncestor(declaration, ts.isBlock) !== condition.thenStatement
  )
    return false;
  const initial = declaration.initializer;
  if (!initial || !ts.isArrayLiteralExpression(initial) || initial.elements.length) return false;
  const path = arrayElement(checker.getTypeAtLocation(paths), checker);
  if (!path || !(path.flags & ts.TypeFlags.String)) return false;
  const choices = typeParts(checker.getTypeAtLocation(guard));
  return (
    choices.some((type) => type.getCallSignatures().length > 0) &&
    choices.some((type) => arrayElement(type, checker)?.flags === ts.TypeFlags.String)
  );
}

// A composite constraint expands its local list of property paths into its own column descriptors.
function constraintColumns(input: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(input) || !ts.isPropertyAccessExpression(input.expression)) return false;
  const { name, expression: paths } = input.expression;
  if (name.text !== 'map' || !ts.isIdentifier(paths)) return false;
  const reduce = input.parent.parent;
  const assignment = reduce.parent;
  if (!ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
  const { left } = assignment;
  if (
    !ts.isPropertyAccessExpression(left) ||
    left.expression.kind !== ts.SyntaxKind.ThisKeyword ||
    left.name.text !== 'columns'
  )
    return false;
  if (!localFieldSelection(paths, checker)) return false;
  const group = arrayElement(checker.getTypeAtLocation(input), checker);
  const column = group && arrayElement(group, checker);
  return (
    !!column &&
    hasFields(column, ['propertyName', 'propertyPath', 'databaseName']) &&
    hasFields(checker.getTypeAtLocation(left.expression), ['target', 'columns'])
  );
}

// Field definitions are discriminated by type and can themselves contain groups and tabs.
function layoutFields(input: Expression, checker: CheckerAdapter): boolean {
  if (ts.isPropertyAccessExpression(input) && input.name.text === 'tabs') {
    if (!hasFields(checker.getTypeAtLocation(input.expression), ['type', 'admin', 'tabs'])) return false;
    return typeParts(checker.getTypeAtLocation(input)).every((list) => {
      const tab = arrayElement(list, checker);
      return !!tab && hasFields(tab, ['fields', 'admin']);
    });
  }
  if (!ts.isIdentifier(input)) return false;
  const item = arrayElement(checker.getTypeAtLocation(input), checker);
  if (!item?.isUnion() || !hasFields(item, ['type', 'admin'])) return false;
  const variants = typeParts(item);
  return variants.some((part) => part.getProperty('fields')) && variants.some((part) => part.getProperty('tabs'));
}

function attributeDefinition(type: TypeAdapter): boolean {
  if (!type.isUnion() || !hasFields(type, ['type', 'writable', 'visible'])) return false;
  const variants = typeParts(type);
  return (
    variants.some((part) => part.getProperty('relation')) && variants.some((part) => part.getProperty('component'))
  );
}

function layoutDictionary(fields: Expression, item: TypeAdapter, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(fields) || !hasFields(item, ['edit', 'list'])) return false;
  const owner = checker.getTypeAtLocation(fields.expression);
  const layouts = owner.getProperty('layouts')?.valueDeclaration;
  return (
    !!layouts && !!owner.getProperty('settings') && hasFields(checker.getTypeAtLocation(layouts), ['edit', 'list'])
  );
}

// A polymorphic relationship declares its target types separately from the selected values.
function relationTargets(input: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(input)) return false;
  const binding = checker.getSymbolAtLocation(input)?.valueDeclaration;
  if (!binding || !ts.isBindingElement(binding) || !ts.isObjectBindingPattern(binding.parent)) return false;
  const key = binding.propertyName ?? binding.name;
  if (!ts.isIdentifier(key) || key.text !== 'relationTo' || !ts.isParameter(binding.parent.parent)) return false;
  const owner = checker.getTypeAtLocation(binding.parent.parent);
  if (!owner.isUnion() || !hasFields(owner, ['hasMany', 'value'])) return false;
  return arrayElement(checker.getTypeAtLocation(input), checker)?.flags === ts.TypeFlags.String;
}

function configuredNames(input: Expression, checker: CheckerAdapter): boolean {
  const list =
    ts.isBinaryExpression(input) &&
    fallbackOperators.has(input.operatorToken.kind) &&
    ts.isArrayLiteralExpression(input.right) &&
    !input.right.elements.length
      ? ts.skipOuterExpressions(input.left)
      : input;
  if (!ts.isPropertyAccessExpression(list)) return false;
  const name = list.name.text;
  if (name !== 'localeCodes' && name !== 'components') return false;
  const element = arrayElement(checker.getNonNullableType(checker.getTypeAtLocation(list)), checker);
  if (!element || !hasBitFlag(element.flags, ts.TypeFlags.StringLike)) return false;
  const owner = checker.getTypeAtLocation(list.expression);
  return name === 'localeCodes'
    ? hasFields(owner, ['locales', 'defaultLocale'])
    : hasFields(owner, ['type', 'required', 'writable', 'visible', 'configurable']);
}

// A router registry accepts either a route declaration or a factory for that same declaration.
function routerRegistry(entry: TypeAdapter, checker: CheckerAdapter): boolean {
  if (!entry.isUnion()) return false;
  const alternatives = typeParts(entry);
  const router = alternatives.find((part) => hasFields(part, ['routes', 'prefix', 'type']));
  const symbol = router?.getSymbol();
  if (!symbol || alternatives.length !== 2) return false;
  const factory = alternatives.find((part) => part !== router);
  const signatures = factory?.getCallSignatures();
  return signatures?.length === 1 && checker.getReturnTypeOfSignature(signatures[0]).getSymbol() === symbol;
}

// Plugins can enable an entry with true or supply per-entry options. Require
// the result to be declared as the same option key on a configuration type.
function pluginOptions(input: Expression, fields: Expression, entry: TypeAdapter, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(fields) || !entry.isUnion()) return false;
  const reduce = input.parent.parent;
  const declaration = reduce.parent;
  if (
    !ts.isVariableDeclaration(declaration) ||
    declaration.initializer !== reduce ||
    !declaration.type ||
    !ts.isIndexedAccessTypeNode(declaration.type)
  )
    return false;
  const key = declaration.type.indexType;
  if (!ts.isLiteralTypeNode(key) || !ts.isStringLiteral(key.literal) || key.literal.text !== fields.name.text)
    return false;
  const alternatives = typeParts(checker.getNonNullableType(entry));
  return (
    alternatives.length === 2 &&
    alternatives.some((part) => hasBitFlag(part.flags, ts.TypeFlags.BooleanLiteral)) &&
    alternatives.some(
      (part) => hasBitFlag(part.flags, ts.TypeFlags.Object) || hasBitFlag(part.flags, ts.TypeFlags.Intersection),
    ) &&
    hasFields(checker.getTypeAtLocation(fields.expression), ['config', 'enabled'])
  );
}

// Only treat a generated member list as metadata when its sole use constructs one TypeScript type.
function typeLiteralMembers(input: Expression, checker: CheckerAdapter): boolean {
  const reduce = input.parent.parent;
  const declaration = reduce.parent;
  if (
    !ts.isVariableDeclaration(declaration) ||
    declaration.initializer !== reduce ||
    !ts.isIdentifier(declaration.name)
  )
    return false;
  const uses = referencesOf(declaration.name, input.getSourceFile(), checker);
  if (uses.length !== 1) return false;
  const call = uses[0].parent;
  if (!ts.isCallExpression(call) || call.arguments[0] !== uses[0]) return false;
  const method = call.expression;
  if (!ts.isPropertyAccessExpression(method) || method.name.text !== 'createTypeLiteralNode') return false;
  const factory = resolveImportedBinding(method.expression, checker);
  return factory?.module === 'typescript' && factory.exported === 'factory';
}

function dictionaryReason(original: Expression, checker: CheckerAdapter): string | undefined {
  const input = singleUseConstValue(original, checker) ?? original;
  if (!ts.isCallExpression(input)) return;
  const source =
    ts.isPropertyAccessExpression(input.expression) &&
    ['filter', 'sort'].includes(input.expression.name.text) &&
    isStandardArrayCall(input, checker)
      ? input.expression.expression
      : input;
  const argument = enumeratedArgument(source, checker);
  if (!argument) return;
  if (typeLiteralMembers(original, checker)) return schemaReason;
  const value = ts.skipOuterExpressions(argument);
  const fields =
    ts.isBinaryExpression(value) &&
    fallbackOperators.has(value.operatorToken.kind) &&
    ts.isObjectLiteralExpression(value.right) &&
    !value.right.properties.length
      ? ts.skipOuterExpressions(value.left)
      : value;
  const indexes = checker.getIndexInfosOfType(checker.getTypeAtLocation(fields));
  for (const { keyType, type } of indexes) {
    if (!hasBitFlag(keyType.flags, ts.TypeFlags.String)) continue;
    if (attributeDefinition(type) || layoutDictionary(fields, type, checker)) return schemaReason;
    if (routerRegistry(type, checker) || pluginOptions(original, fields, type, checker)) return configurationReason;
  }
}

export function metadataReduceReason(input: Expression, checker: CheckerAdapter): string | undefined {
  if (
    nestedFields(input, checker) ||
    constraintColumns(input, checker) ||
    layoutFields(input, checker) ||
    relationTargets(input, checker)
  )
    return schemaReason;
  if (configuredNames(input, checker)) return configurationReason;
  return dictionaryReason(input, checker);
}
