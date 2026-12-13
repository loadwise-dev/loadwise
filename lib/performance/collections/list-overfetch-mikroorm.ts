// MikroORM list reads with no projection: `em.find(Entity, where)` or `em.findAll(Entity)` without
// `fields` or `exclude`, for an entity with large properties.
import { ts } from '../../shared/analysis/compiler.js';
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
// Properties that pick one row; `id` and `_id` count even when the entity's keys cannot be read.
const KEY_DECORATORS = new Set(['PrimaryKey', 'SerializedPrimaryKey', 'Unique']);
const KEY_MODIFIERS = new Set(['primary', 'unique']);
const CONVENTIONAL_KEYS = ['id', '_id'];
const FIX = 'Add `fields` with only the fields the list needs (or `exclude` for the large ones, or mark them `lazy`)';

// An entity's large eagerly loaded properties, and the properties that identify one row.
interface EntityShape {
  wide: SchemaColumn[];
  keys: Set<string>;
}

function newShape(): EntityShape {
  return { wide: [], keys: new Set(CONVENTIONAL_KEYS) };
}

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

function isKeyOptions(options: ObjectLiteralExpression): boolean {
  return isTrue(optionValue(options, 'primary')) || isTrue(optionValue(options, 'unique'));
}

// `@Property({ type: 'json' }) payload` in an `@Entity()` class, and its `@PrimaryKey()` and
// `@Unique()` properties.
function classShape(entity: ClassDeclaration, checker: CheckerAdapter): EntityShape | undefined {
  const isEntity = decoratorsOf(entity).some((decorator) => {
    const call = decoratorCall(decorator);
    return call && ts.isIdentifier(call.callee) && mikroImport(call.callee, checker) === 'Entity';
  });
  if (!isEntity) return;
  const shape = newShape();
  for (const member of entity.members) {
    const name = ts.isPropertyDeclaration(member) ? propertyName(member) : undefined;
    if (!name) continue;
    for (const decorator of decoratorsOf(member)) {
      const call = decoratorCall(decorator);
      const imported = call && ts.isIdentifier(call.callee) ? mikroImport(call.callee, checker) : undefined;
      const options = call?.args[0] && ts.skipOuterExpressions(call.args[0]);
      const literal = options && ts.isObjectLiteralExpression(options) ? options : undefined;
      if (imported && KEY_DECORATORS.has(imported)) shape.keys.add(name);
      if (imported !== 'Property' || !literal) continue;
      if (isKeyOptions(literal)) shape.keys.add(name);
      const type = wideOptionsType(literal, checker);
      if (type) shape.wide.push(wideColumn(name, type));
    }
  }
  return shape;
}

// `p.json<Meta>().nullable()` in defineEntity: the large type it declares, and whether it is a key.
function readBuilder(
  value: Expression,
  builderNames: ReadonlySet<string>,
): { type: string | undefined; key: boolean } | undefined {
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
  const key = modifiers.some((modifier) => KEY_MODIFIERS.has(calleeName(modifier) ?? ''));
  return { type: !unloaded && WIDE_TYPE_KEYS.has(method) ? method : undefined, key };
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
function schemaShape(definition: Expression, checker: CheckerAdapter): EntityShape | undefined {
  if (!ts.isNewExpression(definition) && !ts.isCallExpression(definition)) return;
  const callee = ts.skipOuterExpressions(definition.expression);
  const factory = ts.isIdentifier(callee) ? mikroImport(callee, checker) : undefined;
  const expected = ts.isNewExpression(definition) ? 'EntitySchema' : 'defineEntity';
  const options = definition.arguments?.[0] && ts.skipOuterExpressions(definition.arguments[0]);
  if (factory !== expected || !options || !ts.isObjectLiteralExpression(options)) return;
  const schema = schemaProperties(options, checker);
  if (!schema) return;
  const shape = newShape();
  for (const element of schema.properties.properties) {
    const name = propertyName(element);
    if (!name || !ts.isPropertyAssignment(element)) continue;
    const value = ts.skipOuterExpressions(element.initializer);
    const read = ts.isObjectLiteralExpression(value)
      ? { type: wideOptionsType(value, checker), key: isKeyOptions(value) }
      : readBuilder(value, schema.builderNames);
    if (read?.key) shape.keys.add(name);
    if (read?.type) shape.wide.push(wideColumn(name, read.type));
  }
  return shape;
}

function entityShape(entity: Expression | undefined, checker: CheckerAdapter): EntityShape | undefined {
  const value = entity && ts.skipOuterExpressions(entity);
  if (!value || (!ts.isIdentifier(value) && !ts.isPropertyAccessExpression(value))) return;
  const definition = initializerOf(value, checker);
  if (!definition) return;
  return ts.isClassDeclaration(definition) ? classShape(definition, checker) : schemaShape(definition, checker);
}

// `{ id: 1 }` or `{ email: { $eq: email } }` on a key, or a bare primary key value, picks one row;
// `{ id: { $in: ids } }` does not.
function filtersOneRow(where: Expression | undefined, keys: ReadonlySet<string>): boolean {
  const filter = where && ts.skipOuterExpressions(where);
  if (!filter) return false;
  if (ts.isNumericLiteral(filter) || ts.isStringLiteralLike(filter)) return true;
  if (!ts.isObjectLiteralExpression(filter)) return false;
  return filter.properties.some((property) => {
    const name = propertyName(property);
    const value = name !== undefined && keys.has(name) ? optionValue(filter, name) : undefined;
    if (!value) return false;
    if (ts.isArrayLiteralExpression(value)) return false;
    if (!ts.isObjectLiteralExpression(value)) return true;
    return value.properties.length === 1 && propertyName(value.properties[0]) === '$eq';
  });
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
  const shape = entityShape(call.arguments[0], checker);
  if (!shape?.wide.length) return;
  const where = method === 'find' ? call.arguments[1] : options && optionValue(options, 'where');
  if (filtersOneRow(where, shape.keys)) return;
  return { query: call, node: access.name, label: `${method}()`, columns: shape.wide, fix: FIX };
}

export { mikroOrmWideList };
