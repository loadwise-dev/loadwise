// MikroORM list reads with no projection: `em.find(Entity, where)` or `em.findAll(Entity)` without
// `fields` or `exclude`, for an entity with large properties.
import { ts } from '../engine/compiler.js';
import { declaredMikroOrmOwner, methodOwner } from '../orm/orm-owners.js';
import {
  calleeName,
  decoratorCall,
  decoratorsOf,
  initializerOf,
  propertyName,
  stringValue,
} from '../schema/ts-helpers.js';
import { isQuietLimit, optionValue, readsOneRow, wideColumn } from './list-overfetch-shared.js';
import type {
  CallExpression,
  ClassDeclaration,
  Expression,
  Identifier,
  ObjectLiteralExpression,
  PropertyAccessExpression,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { SchemaColumn } from '../types/schema-model.js';
import type { WideList } from './list-overfetch-shared.js';

const MIKRO_ORM_PACKAGE = /^(?:@mikro-orm\/.+|@medusajs\/framework\/mikro-orm(?:\/.+)?)$/;
const MIKRO_ORM_OWNER = 'MikroORM';
// Where the options argument sits: `find(entity, where, options)`, `findAll(entity, options)`.
const OPTIONS_INDEX: Readonly<Record<string, number>> = { find: 2, findAll: 1 };
// Type names as written in `type: '...'`, compared lowercase.
const WIDE_TYPE_NAMES = new Set([
  'json',
  'jsonb',
  'text',
  'blob',
  'uint8array',
  'jsontype',
  'texttype',
  'blobtype',
  'uint8arraytype',
]);
const WIDE_TYPE_CLASSES = new Set(['JsonType', 'TextType', 'BlobType', 'Uint8ArrayType']);
// `types.json` or its alias `t.json`, and the `p.json()` builders of defineEntity.
const TYPE_MAPS = new Set(['types', 't']);
const WIDE_TYPE_KEYS = new Set(['json', 'text', 'blob', 'uint8array']);
const WIDE_COLUMN_TYPES = new Set([
  'json',
  'jsonb',
  'text',
  'mediumtext',
  'longtext',
  'blob',
  'mediumblob',
  'longblob',
  'bytea',
]);
const FIX = 'Add `fields` with only the fields the list needs (or `exclude` for the large ones, or mark them `lazy`)';

// The name an identifier imports from a MikroORM package, whether or not its types are installed.
function mikroImport(name: Identifier, checker: CheckerAdapter): string | undefined {
  const declaration = checker.getSymbolAtLocation(name)?.declarations?.[0];
  if (!declaration || !ts.isImportSpecifier(declaration)) return;
  const specifier = declaration.parent.parent.parent.moduleSpecifier;
  if (!ts.isStringLiteral(specifier) || !MIKRO_ORM_PACKAGE.test(specifier.text)) return;
  return (declaration.propertyName ?? declaration.name).text;
}

// `JsonType`, `new JsonType()`, `types.json` or `'json'` -> the large type it names.
function wideTypeValue(value: Expression | undefined, checker: CheckerAdapter): string | undefined {
  const type = value && ts.skipOuterExpressions(value);
  if (!type) return;
  const text = stringValue(type);
  if (text !== undefined) return WIDE_TYPE_NAMES.has(text.toLowerCase()) ? text : undefined;
  const constructed = ts.isNewExpression(type) ? ts.skipOuterExpressions(type.expression) : type;
  if (ts.isIdentifier(constructed)) {
    const imported = mikroImport(constructed, checker);
    return imported && WIDE_TYPE_CLASSES.has(imported) ? imported : undefined;
  }
  if (
    ts.isPropertyAccessExpression(type) &&
    ts.isIdentifier(type.expression) &&
    TYPE_MAPS.has(mikroImport(type.expression, checker) ?? '') &&
    WIDE_TYPE_KEYS.has(type.name.text)
  ) {
    return type.name.text;
  }
}

function isTrue(value: Expression | undefined): boolean {
  return !!value && ts.skipOuterExpressions(value).kind === ts.SyntaxKind.TrueKeyword;
}

function isFalse(value: Expression | undefined): boolean {
  return !!value && ts.skipOuterExpressions(value).kind === ts.SyntaxKind.FalseKeyword;
}

// `{ type: 'json' }` or `{ columnType: 'text' }` on a stored, eagerly loaded scalar property.
function wideOptionsType(options: ObjectLiteralExpression, checker: CheckerAdapter): string | undefined {
  if (options.properties.some(ts.isSpreadAssignment)) return;
  if (isTrue(optionValue(options, 'lazy')) || isFalse(optionValue(options, 'persist'))) return;
  if (['formula', 'kind', 'reference', 'entity'].some((name) => optionValue(options, name))) return;
  const columnType = stringValue(optionValue(options, 'columnType'));
  if (columnType !== undefined) return WIDE_COLUMN_TYPES.has(columnType.toLowerCase()) ? columnType : undefined;
  return wideTypeValue(optionValue(options, 'type'), checker);
}

// `@Property({ type: 'json' }) payload` in an `@Entity()` class.
function classWideColumns(entity: ClassDeclaration, checker: CheckerAdapter): SchemaColumn[] | undefined {
  const isEntity = decoratorsOf(entity).some((decorator) => {
    const call = decoratorCall(decorator);
    return call && ts.isIdentifier(call.callee) && mikroImport(call.callee, checker) === 'Entity';
  });
  if (!isEntity) return;
  const columns: SchemaColumn[] = [];
  for (const member of entity.members) {
    const name = ts.isPropertyDeclaration(member) ? propertyName(member) : undefined;
    const property = decoratorsOf(member)
      .map(decoratorCall)
      .find((call) => call && ts.isIdentifier(call.callee) && mikroImport(call.callee, checker) === 'Property');
    const options = property?.args[0] && ts.skipOuterExpressions(property.args[0]);
    const type = options && ts.isObjectLiteralExpression(options) ? wideOptionsType(options, checker) : undefined;
    if (name && type) columns.push(wideColumn(name, type));
  }
  return columns;
}

// `p.json<Meta>().nullable()` in defineEntity: the builder, then its modifiers.
function wideBuilderType(value: Expression, builderNames: ReadonlySet<string>): string | undefined {
  const calls: CallExpression[] = [];
  let current = ts.skipOuterExpressions(value);
  while (ts.isCallExpression(current) && ts.isPropertyAccessExpression(current.expression)) {
    calls.unshift(current);
    current = ts.skipOuterExpressions(current.expression.expression);
  }
  const [builder, ...modifiers] = calls;
  if (!builder || !ts.isIdentifier(current) || !builderNames.has(current.text)) return;
  const method = calleeName(builder) ?? '';
  const unloaded = modifiers.some((modifier) => {
    const name = calleeName(modifier);
    return name === 'lazy' || name === 'formula' || (name === 'persist' && isFalse(modifier.arguments[0]));
  });
  return !unloaded && WIDE_TYPE_KEYS.has(method) ? method : undefined;
}

// The `properties` of an EntitySchema or defineEntity: an object, or `(p) => ({ ... })`.
function schemaProperties(
  options: ObjectLiteralExpression,
  checker: CheckerAdapter,
): { properties: ObjectLiteralExpression; builderNames: Set<string> } | undefined {
  let properties = optionValue(options, 'properties');
  properties = properties && ts.skipOuterExpressions(properties);
  const builderNames = new Set<string>();
  if (properties && ts.isArrowFunction(properties) && !ts.isBlock(properties.body)) {
    const [parameter] = properties.parameters;
    if (parameter && ts.isIdentifier(parameter.name)) builderNames.add(parameter.name.text);
    properties = ts.skipOuterExpressions(properties.body);
  }
  if (!properties || !ts.isObjectLiteralExpression(properties)) return;
  for (const element of properties.properties) {
    if (!ts.isPropertyAssignment(element)) continue;
    let root = ts.skipOuterExpressions(element.initializer);
    while (ts.isCallExpression(root) && ts.isPropertyAccessExpression(root.expression))
      root = ts.skipOuterExpressions(root.expression.expression);
    if (ts.isIdentifier(root) && mikroImport(root, checker) === 'p') builderNames.add(root.text);
  }
  return { properties, builderNames };
}

// `new EntitySchema({ properties: { body: { type: 'text' } } })` or
// `defineEntity({ properties: { meta: p.json() } })`.
function schemaWideColumns(definition: Expression, checker: CheckerAdapter): SchemaColumn[] | undefined {
  if (!ts.isNewExpression(definition) && !ts.isCallExpression(definition)) return;
  const callee = ts.skipOuterExpressions(definition.expression);
  const factory = ts.isIdentifier(callee) ? mikroImport(callee, checker) : undefined;
  const expected = ts.isNewExpression(definition) ? 'EntitySchema' : 'defineEntity';
  const options = definition.arguments?.[0] && ts.skipOuterExpressions(definition.arguments[0]);
  if (factory !== expected || !options || !ts.isObjectLiteralExpression(options)) return;
  const schema = schemaProperties(options, checker);
  if (!schema) return;
  const columns: SchemaColumn[] = [];
  for (const element of schema.properties.properties) {
    const name = propertyName(element);
    if (!name || !ts.isPropertyAssignment(element)) continue;
    const value = ts.skipOuterExpressions(element.initializer);
    const type = ts.isObjectLiteralExpression(value)
      ? wideOptionsType(value, checker)
      : wideBuilderType(value, schema.builderNames);
    if (type) columns.push(wideColumn(name, type));
  }
  return columns;
}

function entityWideColumns(entity: Expression | undefined, checker: CheckerAdapter): SchemaColumn[] | undefined {
  const value = entity && ts.skipOuterExpressions(entity);
  if (!value || (!ts.isIdentifier(value) && !ts.isPropertyAccessExpression(value))) return;
  const definition = initializerOf(value, checker);
  if (!definition) return;
  return ts.isClassDeclaration(definition)
    ? classWideColumns(definition, checker)
    : schemaWideColumns(definition, checker);
}

function isMikroOrmReceiver(access: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  return (
    methodOwner(access.name, checker) === MIKRO_ORM_OWNER ||
    declaredMikroOrmOwner(access.expression, checker) === MIKRO_ORM_OWNER
  );
}

function mikroOrmWideList(
  call: CallExpression,
  access: PropertyAccessExpression,
  checker: CheckerAdapter,
): WideList | undefined {
  const method = access.name.text;
  if (!Object.hasOwn(OPTIONS_INDEX, method) || !isMikroOrmReceiver(access, checker)) return;
  const argument = call.arguments[OPTIONS_INDEX[method]];
  const options = argument && ts.skipOuterExpressions(argument);
  if (options && !ts.isObjectLiteralExpression(options)) return;
  if (options?.properties.some(ts.isSpreadAssignment)) return;
  if (options && (optionValue(options, 'fields') || optionValue(options, 'exclude'))) return;
  if (options && isQuietLimit(optionValue(options, 'limit'))) return;
  if (readsOneRow(call)) return;
  const columns = entityWideColumns(call.arguments[0], checker);
  if (!columns?.length) return;
  return { query: call, node: access.name, label: `${method}()`, columns, fix: FIX };
}

export { mikroOrmWideList };
