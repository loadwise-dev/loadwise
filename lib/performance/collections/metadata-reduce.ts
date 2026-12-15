import { ts } from '../../shared/analysis/compiler.js';
import { isStandardArrayCall } from './repeated.js';
import { enumeratedArgument } from './collection-bounds.js';
import { fallbackOperators, typeParts } from './collection-bindings.js';
import type { Expression } from 'typescript';
import type { CheckerAdapter, TypeAdapter } from '../../shared/types.js';

const schemaReason =
  'Combines field declarations for one schema. Review the copy cost if schemas are generated from data or contain many fields.';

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

function schemaDictionary(input: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(input)) return false;
  const source =
    ts.isPropertyAccessExpression(input.expression) &&
    input.expression.name.text === 'filter' &&
    isStandardArrayCall(input, checker)
      ? input.expression.expression
      : input;
  const argument = enumeratedArgument(source, checker);
  if (!argument) return false;
  const value = ts.skipOuterExpressions(argument);
  const fields =
    ts.isBinaryExpression(value) &&
    fallbackOperators.has(value.operatorToken.kind) &&
    ts.isObjectLiteralExpression(value.right) &&
    !value.right.properties.length
      ? ts.skipOuterExpressions(value.left)
      : value;
  const indexes = checker.getIndexInfosOfType(checker.getTypeAtLocation(fields));
  return indexes.some(
    ({ keyType, type }) =>
      !!(keyType.flags & ts.TypeFlags.String) && (attributeDefinition(type) || layoutDictionary(fields, type, checker)),
  );
}

export function metadataReduceReason(input: Expression, checker: CheckerAdapter): string | undefined {
  if (
    nestedFields(input, checker) ||
    constraintColumns(input, checker) ||
    layoutFields(input, checker) ||
    schemaDictionary(input, checker)
  )
    return schemaReason;
}
