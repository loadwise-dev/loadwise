import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { hasUseClientDirective } from '../../shared/analysis/execution-context.js';
import {
  constInitializer,
  referencesOf,
  resolveImportedBinding,
  singleUseConstValue,
} from '../../shared/analysis/ast-semantics.js';
import { isStandardArrayCall } from './repeated.js';
import { enumeratedArgument } from './collection-bounds.js';
import {
  fallbackOperators,
  mayChange,
  smallLiteralLimit,
  syncCallback,
  typeParts,
  writtenBindings,
} from './collection-bindings.js';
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

// A helper can erase the column type with Record<string, any> or string[].
// Require direct calls and no reassignment of the parameter.
function allLocalInputs(
  fields: Expression,
  checker: CheckerAdapter,
  accepts: (argument: Expression) => boolean,
): boolean {
  if (!ts.isIdentifier(fields)) return false;
  const parameter = checker.getSymbolAtLocation(fields)?.valueDeclaration;
  if (!parameter || !ts.isParameter(parameter) || !ts.isIdentifier(parameter.name)) return false;
  const owner = parameter.parent;
  if (!ts.isArrowFunction(owner) || owner.parameters.length !== 1 || parameter.initializer || parameter.dotDotDotToken)
    return false;
  if (referencesOf(parameter.name, owner.body, checker).length !== 1) return false;
  const declaration = owner.parent;
  if (
    !ts.isVariableDeclaration(declaration) ||
    !ts.isIdentifier(declaration.name) ||
    !(declaration.parent.flags & ts.NodeFlags.Const) ||
    !ts.isExternalModule(fields.getSourceFile()) ||
    hasBitFlag(ts.getCombinedModifierFlags(declaration), ts.ModifierFlags.Export)
  )
    return false;
  const calls = referencesOf(declaration.name, fields.getSourceFile(), checker);
  return (
    calls.length > 0 &&
    calls.every((reference) => {
      const call = reference.parent;
      if (!ts.isCallExpression(call) || call.expression !== reference) return false;
      const [argument] = call.arguments;
      return !!argument && accepts(argument);
    })
  );
}

function modelIdentifiers(list: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(list)) return false;
  const map = constInitializer(list, checker);
  if (
    !map ||
    !ts.isCallExpression(map) ||
    !ts.isPropertyAccessExpression(map.expression) ||
    map.expression.name.text !== 'map' ||
    !isStandardArrayCall(map, checker)
  )
    return false;
  const callback = syncCallback(map.arguments[0]);
  if (!callback || !ts.isPropertyAccessExpression(callback.body) || callback.body.name.text !== 'uid') return false;
  const model = callback.body.expression;
  if (
    !callback.parameters.length ||
    !ts.isIdentifier(model) ||
    checker.getSymbolAtLocation(model)?.valueDeclaration !== callback.parameters[0]
  )
    return false;
  const type = checker.getTypeAtLocation(model);
  if (!hasFields(type, ['attributes', 'indexes', 'foreignKeys'])) return false;
  const block = ts.findAncestor(map, ts.isBlock);
  return (
    !!block &&
    !writtenBindings(block, checker).aliases.has(list.text) &&
    !mayChange(checker.getSymbolAtLocation(list), block, checker)
  );
}

// A list may be initialized empty and populated with optional literal names.
// Only direct conditional pushes are safe, never loops, callbacks or aliases.
function literalNames(list: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(list)) return false;
  const initial = constInitializer(list, checker);
  if (!initial || !ts.isArrayLiteralExpression(initial) || initial.elements.length) return false;
  const block = ts.findAncestor(initial, ts.isBlock);
  if (!block || !ts.isBlock(block)) return false;
  if (
    ts.findAncestor(list, ts.isBlock) !== block ||
    ts.findAncestor(list, ts.isFunctionLike) !== ts.findAncestor(initial, ts.isFunctionLike)
  )
    return false;
  const references = referencesOf(list, block, checker);
  const owner = ts.findAncestor(initial, ts.isFunctionLike);
  if (references.some((use) => ts.findAncestor(use, ts.isFunctionLike) !== owner)) return false;
  const uses = references.filter((use) => use.pos >= initial.end && use.pos < list.pos);
  return (
    uses.length <= smallLiteralLimit &&
    uses.every((use) => {
      const method = use.parent;
      if (!ts.isPropertyAccessExpression(method) || method.expression !== use || method.name.text !== 'push')
        return false;
      const call = method.parent;
      if (!ts.isCallExpression(call) || call.arguments.length !== 1 || !ts.isStringLiteralLike(call.arguments[0]))
        return false;
      const branch = call.parent.parent;
      return (
        ts.isExpressionStatement(call.parent) &&
        ts.isBlock(branch) &&
        ts.isIfStatement(branch.parent) &&
        branch.parent.parent === block
      );
    })
  );
}

function modelNameGroups(input: Expression, checker: CheckerAdapter): boolean {
  if (arrayElement(checker.getTypeAtLocation(input), checker)?.flags !== ts.TypeFlags.String) return false;
  let hasModels = false;
  return (
    allLocalInputs(input, checker, (argument) => {
      if (!ts.isArrayLiteralExpression(argument)) return literalNames(argument, checker);
      hasModels = true;
      return (
        argument.elements.length > 0 &&
        argument.elements.every(
          (element) => ts.isSpreadElement(element) && modelIdentifiers(element.expression, checker),
        )
      );
    }) && hasModels
  );
}

function literalMembers(type: TypeAdapter) {
  const declaration = type.getSymbol()?.declarations?.[0];
  if (declaration && ts.isTypeLiteralNode(declaration)) return declaration.members;
}

// The spread can select any registry branch, including an indexed subgroup.
// Require one shared group type with no deeper registries hidden under it.
function sharedFactoryGroup(registry: TypeAdapter, section: string, slot: string, checker: CheckerAdapter) {
  const members = literalMembers(registry);
  if (!members || registry.getProperty(section)) return;
  let group: TypeAdapter | undefined;
  for (const member of members) {
    if (!ts.isPropertySignature(member) || !member.type || member.questionToken) return;
    let branch = checker.getTypeAtLocation(member.type);
    const entries = literalMembers(branch);
    if (entries?.length === 1 && ts.isIndexSignatureDeclaration(entries[0]) && entries[0].type)
      branch = checker.getTypeAtLocation(entries[0].type);
    if (!branch.getSymbol() || (group && group.getSymbol() !== branch.getSymbol())) return;
    group = branch;
  }
  if (!group || group.getProperty(slot)) return;
  const callbacks = (type: TypeAdapter) => arrayElement(type, checker)?.getCallSignatures().length === 1;
  const fields = literalMembers(group);
  if (
    !fields?.every((field) => {
      if (!ts.isPropertySignature(field) || !ts.isIdentifier(field.name) || !field.type) return false;
      const type = checker.getTypeAtLocation(field.type);
      if (field.name.text !== section) return callbacks(type);
      return literalMembers(type)?.every(
        (entry) => ts.isPropertySignature(entry) && entry.type && callbacks(checker.getTypeAtLocation(entry.type)),
      );
    })
  )
    return;
  return group;
}

function registryGroup(registry: TypeAdapter, prefix: Expression, segments: Expression[], checker: CheckerAdapter) {
  let key = prefix;
  if (ts.isSpreadElement(prefix)) {
    const branch = singleUseConstValue(prefix.expression, checker);
    if (!branch) {
      const [section, slot] = segments;
      if (segments.length !== 2 || !ts.isStringLiteral(section) || !ts.isStringLiteral(slot)) return;
      if (arrayElement(checker.getTypeAtLocation(prefix.expression), checker)?.flags !== ts.TypeFlags.String) return;
      return sharedFactoryGroup(registry, section.text, slot.text, checker);
    }
    if (!ts.isArrayLiteralExpression(branch) || branch.elements.length !== 1) return;
    key = branch.elements[0];
  }
  if (!ts.isStringLiteral(key)) return;
  const property = registry.getProperty(key.text)?.valueDeclaration;
  if (property) return checker.getTypeAtLocation(property);
}

// A typed list of extension factories read from an instance's registry.
// A dynamically selected list of records lacks the factory signature.
function extensionFactories(source: Expression, input: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(source) || source.arguments.length !== 3) return false;
  const [registry, path, fallback] = source.arguments;
  if (
    !ts.isPropertyAccessExpression(registry) ||
    registry.expression.kind !== ts.SyntaxKind.ThisKeyword ||
    !ts.isArrayLiteralExpression(path) ||
    !ts.isArrayLiteralExpression(fallback) ||
    fallback.elements.length
  )
    return false;
  const lookup = resolveImportedBinding(source.expression, checker);
  if (lookup?.module !== 'lodash/get' || lookup.exported !== 'default') return false;
  const factory = arrayElement(checker.getTypeAtLocation(input), checker);
  const signatures = factory?.getCallSignatures();
  if (signatures?.length !== 1 || !checker.isArrayType(checker.getReturnTypeOfSignature(signatures[0]))) return false;
  const registryType = checker.getTypeAtLocation(registry);
  const [prefix, ...segments] = path.elements;
  if (!prefix || !segments.length || !factory?.aliasSymbol) return false;
  let group = registryGroup(registryType, prefix, segments, checker);
  if (!group) return false;
  for (const segment of segments) {
    if (!ts.isStringLiteral(segment)) return false;
    const property = group.getProperty(segment.text)?.valueDeclaration;
    if (!property) return false;
    group = checker.getTypeAtLocation(property);
  }
  return arrayElement(group, checker)?.aliasSymbol === factory.aliasSymbol;
}

function dictionaryReason(original: Expression, checker: CheckerAdapter): string | undefined {
  const input = singleUseConstValue(original, checker) ?? original;
  if (!ts.isCallExpression(input)) return;
  if (extensionFactories(input, original, checker))
    return 'Combines sections supplied by registered extensions. Review the copy cost if extensions produce many sections.';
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
  if (
    indexes.length &&
    allLocalInputs(
      fields,
      checker,
      (argument) =>
        ts.isPropertyAccessExpression(argument) &&
        argument.name.text === 'attributes' &&
        hasFields(checker.getTypeAtLocation(argument.expression), ['uid', 'tableName', 'indexes', 'foreignKeys']),
    )
  )
    return 'Local callers pass model attribute declarations. Review the copy cost if other callers supply runtime dictionaries.';
  for (const { keyType, type } of indexes) {
    if (!hasBitFlag(keyType.flags, ts.TypeFlags.String)) continue;
    if (attributeDefinition(type) || layoutDictionary(fields, type, checker)) return schemaReason;
    if (routerRegistry(type, checker) || pluginOptions(original, fields, type, checker)) return configurationReason;
  }
}

// A paginated action supplies one page to an option-state reducer. A batch of
// documents passed directly by a caller can instead contain every selected row.
function paginatedOptions(input: Expression, checker: CheckerAdapter): boolean {
  if (
    !ts.isPropertyAccessExpression(input) ||
    !['docs', 'items', 'results'].includes(input.name.text) ||
    !hasUseClientDirective(input.getSourceFile())
  )
    return false;
  const page = input.expression;
  if (!ts.isIdentifier(page) || !hasFields(checker.getTypeAtLocation(page), ['limit', 'totalPages', 'hasNextPage']))
    return false;
  const field = checker.getSymbolAtLocation(page)?.valueDeclaration;
  if (!field || !ts.isBindingElement(field) || !ts.isObjectBindingPattern(field.parent)) return false;
  const declaration = field.parent.parent;
  if (!ts.isVariableDeclaration(declaration) || !declaration.initializer || !ts.isIdentifier(declaration.initializer))
    return false;
  if (!ts.isVariableDeclarationList(declaration.parent) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return false;
  const reducer = ts.findAncestor(input, ts.isFunctionLike);
  if (!reducer || !ts.isArrowFunction(reducer) || !reducer.type || reducer.parameters.length !== 2) return false;
  const [state, action] = reducer.parameters;
  if (
    !checker.getTypeAtLocation(action).isUnion() ||
    checker.getSymbolAtLocation(declaration.initializer)?.valueDeclaration !== action
  )
    return false;
  const option = arrayElement(checker.getTypeAtLocation(state), checker);
  const output = arrayElement(checker.getTypeAtLocation(reducer.type), checker);
  return (
    !!option &&
    !!option.getSymbol() &&
    option.getSymbol() === output?.getSymbol() &&
    hasFields(option, ['label', 'value', 'options'])
  );
}

// A numeric path segment is displayed as a one-based index on the preceding
// label. A separator or an unrelated localization import is insufficient.
function formatsPathIndex(reduce: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(reduce)) return false;
  const callback = syncCallback(reduce.arguments[0]);
  if (!callback || !ts.isBlock(callback.body)) return false;
  const segment = callback.parameters[1]?.name;
  if (!segment || !ts.isIdentifier(segment)) return false;
  const [branch] = callback.body.statements;
  if (!branch || !ts.isIfStatement(branch) || !ts.isCallExpression(branch.expression)) return false;
  const test = branch.expression.expression;
  if (
    !ts.isPropertyAccessExpression(test) ||
    test.name.text !== 'test' ||
    !ts.isRegularExpressionLiteral(test.expression) ||
    test.expression.text !== '/^\\d+$/'
  )
    return false;
  const uses = referencesOf(segment, callback.body, checker);
  if (uses[0] !== branch.expression.arguments[0]) return false;
  return uses.some((use) => {
    const call = use.parent;
    if (
      !ts.isCallExpression(call) ||
      !ts.isIdentifier(call.expression) ||
      call.expression.text !== 'Number' ||
      call.arguments[0] !== use ||
      use.pos < branch.thenStatement.pos ||
      use.end > branch.thenStatement.end
    )
      return false;
    const sum = call.parent;
    return (
      ts.isBinaryExpression(sum) &&
      sum.left === call &&
      sum.operatorToken.kind === ts.SyntaxKind.PlusToken &&
      ts.isNumericLiteral(sum.right) &&
      sum.right.text === '1' &&
      ts.isTemplateSpan(sum.parent) &&
      ts.isArrayLiteralExpression(sum.parent.parent.parent)
    );
  });
}

function breadcrumbLabel(input: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(input)) return false;
  const join = input.parent.parent.parent;
  if (!ts.isPropertyAccessExpression(join) || join.name.text !== 'join' || !ts.isCallExpression(join.parent))
    return false;
  const [separator] = join.parent.arguments;
  if (!separator || !ts.isStringLiteralLike(separator) || !/^\s+[›»>]\s+$/.test(separator.text)) return false;
  const formatter = join.parent.parent;
  if (
    !ts.isArrowFunction(formatter) ||
    formatter.parameters.length !== 1 ||
    checker.getSymbolAtLocation(input)?.valueDeclaration !== formatter.parameters[0]
  )
    return false;
  if (arrayElement(checker.getTypeAtLocation(input), checker)?.flags !== ts.TypeFlags.String) return false;
  return formatsPathIndex(join.expression, checker);
}

export function metadataReduceReason(input: Expression, checker: CheckerAdapter): string | undefined {
  if (paginatedOptions(input, checker))
    return 'Builds UI options from a paginated action. Check page sizes and whether the API can return all options at once.';
  if (breadcrumbLabel(input, checker))
    return 'Formats a breadcrumb for display. Review the copy cost for deep paths or formatting repeated across many entries.';
  if (
    nestedFields(input, checker) ||
    constraintColumns(input, checker) ||
    layoutFields(input, checker) ||
    relationTargets(input, checker)
  )
    return schemaReason;
  if (configuredNames(input, checker)) return configurationReason;
  if (ts.isIdentifier(input) && modelNameGroups(input, checker))
    return 'Local calls enumerate model identifiers and fixed names. Review copy costs for large or generated schemas.';
  return dictionaryReason(input, checker);
}
