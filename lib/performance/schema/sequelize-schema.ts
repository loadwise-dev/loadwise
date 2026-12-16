import {
  effectiveProperty,
  outermostExpression,
  referencesOf,
  staticMemberName,
} from '../../shared/analysis/ast-semantics.js';
import { ts } from '../../shared/analysis/compiler.js';
import { allDefined, createTable, createColumn, createIndex, mergePrimaryKeys } from './model.js';
import {
  schemaCache,
  declaredInPackage,
  resolvedSymbol,
  calleeName,
  initializerOf,
  stringValue,
  propertyName,
  objectProperty,
  decoratorsOf,
  decoratorCall,
  location,
} from './ts-helpers.js';
import type {
  CallExpression,
  ClassDeclaration,
  ClassElement,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
} from 'typescript';
import { snakeCase } from '../../shared/system/text-helpers.js';
import type { CheckerAdapter } from '../../shared/types.js';
import type { DecoratorCall } from '../types/decorator-call.js';
import type { SchemaColumn, SchemaIndex, SchemaIndexKey, SchemaTable } from '../types/schema-model.js';

interface ColumnSource {
  name: string;
  dbName: string | undefined;
  type: string;
  node: Node;
}

const sequelizePackages = ['sequelize', 'sequelize-typescript', '@sequelize/core'];
const tableCache = schemaCache();

// Sequelize's default table name is the pluralized model name.
function pluralize(name: string): string {
  if (/[^aeiou]y$/i.test(name)) return name.slice(0, -1) + 'ies';
  if (/(?:s|x|z|ch|sh)$/i.test(name)) return name + 'es';
  return name + 's';
}

function isTrue(node: Node | undefined): boolean {
  return node?.kind === ts.SyntaxKind.TrueKeyword;
}

// Whether the attribute options may define `get`. A spread this checker cannot read may supply a
// getter, so it counts as one: the SQL advice then stays behind the demonstrated `raw: true` read.
function hasGetterOption(options: Node | undefined): boolean {
  if (!options || !ts.isObjectLiteralExpression(options)) return false;
  return options.properties.some(
    (property) =>
      ts.isSpreadAssignment(property) ||
      ((ts.isPropertyAssignment(property) ||
        ts.isShorthandPropertyAssignment(property) ||
        ts.isMethodDeclaration(property)) &&
        propertyName(property) === 'get' &&
        (!ts.isPropertyAssignment(property) ||
          (property.initializer.kind !== ts.SyntaxKind.UndefinedKeyword &&
            property.initializer.kind !== ts.SyntaxKind.NullKeyword))),
  );
}

// `DataType.BOOLEAN`, `DataTypes.ENUM('a')` or `{ type: DataType.BOOLEAN }`.
function dataTypeName(node: Node | undefined): string | undefined {
  let value: Node | undefined = node && ts.skipOuterExpressions(node);
  if (value && ts.isObjectLiteralExpression(value)) value = objectProperty(value, 'type');
  if (value && ts.isCallExpression(value)) value = ts.skipOuterExpressions(value.expression);
  if (value && ts.isPropertyAccessExpression(value)) return value.name.text.toLowerCase();
}

function columnKind(typeName: string | undefined): string {
  if (typeName === 'boolean') return 'boolean';
  if (typeName === 'enum') return 'enum';
  return typeName ?? 'unknown';
}

// `['a', { name: 'b', order: 'DESC' }, { attribute: 'c' }]` -> index keys; undefined when any is
// unreadable.
function indexKeys(fields: Node | undefined, operator: string | undefined): SchemaIndexKey[] | undefined {
  const value = fields && ts.skipOuterExpressions(fields);
  if (!value || !ts.isArrayLiteralExpression(value) || !value.elements.length) return;
  const keys = value.elements.map((element) => {
    const item = ts.skipOuterExpressions(element);
    const column = stringValue(item) ?? stringValue(objectProperty(item, 'name') ?? objectProperty(item, 'attribute'));
    if (column === undefined) return;
    const key: SchemaIndexKey = { column };
    const order = stringValue(objectProperty(item, 'order'));
    if (order) key.direction = order.toLowerCase();
    const opclass = stringValue(objectProperty(item, 'operator')) ?? operator;
    if (opclass) key.opclass = opclass;
    return key;
  });
  return allDefined(keys) ? keys : undefined;
}

function optionIndex(entry: Expression, line: number): SchemaIndex | undefined {
  const value = ts.skipOuterExpressions(entry);
  if (!ts.isObjectLiteralExpression(value)) return;
  const keys = indexKeys(objectProperty(value, 'fields'), stringValue(objectProperty(value, 'operator')));
  const type = stringValue(objectProperty(value, 'type'))?.toLowerCase();
  if (!keys || (type && !['unique', 'fulltext', 'spatial'].includes(type))) return;
  const using = stringValue(objectProperty(value, 'using') ?? objectProperty(value, 'method'));
  const where = objectProperty(value, 'where');
  const index = createIndex({
    name: stringValue(objectProperty(value, 'name')),
    keys,
    unique: isTrue(objectProperty(value, 'unique')) || type === 'unique',
    method: type === 'fulltext' || type === 'spatial' ? type : (using ?? 'btree').toLowerCase(),
    predicate: where ? where.getText() : undefined,
    line,
  });
  index.source = 'indexes';
  return index;
}

// A named unique constraint spans all attributes that use that name, in declaration order.
function addColumnUnique(groups: Map<string | symbol, SchemaIndex>, column: SchemaColumn, option: Node | undefined) {
  const name = stringValue(option);
  if (!name && !isTrue(option)) return;
  const key = name ?? Symbol(column.name);
  let index = groups.get(key);
  if (!index) {
    index = createIndex({ name, keys: [], unique: true, line: column.line });
    index.source = name ? 'unique' : 'unique: true';
    index.constraint = true;
    groups.set(key, index);
  }
  index.keys.push({ column: column.name });
}

// Model options shared by @Table({...}), Model.init(attrs, {...}) and sequelize.define(name, attrs,
// {...}).
function applyOptions(table: SchemaTable, options: ObjectLiteralExpression | undefined, modelName: string): void {
  const explicit = stringValue(objectProperty(options, 'tableName'));
  const frozen = isTrue(objectProperty(options, 'freezeTableName'));
  table.dbName = explicit ?? (frozen ? modelName : pluralize(modelName));
  const schema = stringValue(objectProperty(options, 'schema'));
  if (schema) table.dbName = schema + '.' + table.dbName;
  table.underscored = isTrue(objectProperty(options, 'underscored'));
  const timestamps = objectProperty(options, 'timestamps');
  const extraColumns: string[] = timestamps?.kind === ts.SyntaxKind.FalseKeyword ? [] : ['createdAt', 'updatedAt'];
  if (isTrue(objectProperty(options, 'paranoid'))) extraColumns.push('deletedAt');
  table.implicitColumns = extraColumns;
  const indexes = objectProperty(options, 'indexes');
  if (!indexes) return;
  if (!ts.isArrayLiteralExpression(indexes)) {
    table.complete = false;
    return;
  }
  for (const entry of indexes.elements) {
    const index = optionIndex(entry, location(entry).line);
    if (index) table.indexes.push(index);
    else table.complete = false;
  }
}

function addColumn(table: SchemaTable, { name, dbName, type, node }: ColumnSource): SchemaColumn {
  const where = location(node);
  const column = createColumn({
    name,
    dbName: dbName ?? name,
    type,
    file: where.file,
    line: where.line,
    column: where.column,
  });
  table.columns.set(name, column);
  return column;
}

function finishTable(table: SchemaTable): SchemaTable {
  mergePrimaryKeys(table);
  for (const name of table.implicitColumns ?? []) {
    if (!table.columns.has(name)) table.columns.set(name, createColumn({ name, dbName: name, type: 'date' }));
  }
  delete table.implicitColumns;
  if (!table.indexes.some((index) => index.primary)) {
    if (!table.columns.has('id')) table.columns.set('id', createColumn({ name: 'id', dbName: 'id', type: 'integer' }));
    table.indexes.push(createIndex({ keys: [{ column: 'id' }], unique: true, primary: true }));
  }
  if (table.underscored) {
    for (const column of table.columns.values()) {
      if (column.dbName === column.name) column.dbName = snakeCase(column.name);
    }
  }
  delete table.underscored;
  for (const index of table.indexes) index.file ??= table.file;
  return table;
}

function newTable(nameNode: Node, modelName: string): SchemaTable {
  const where = location(nameNode);
  const table = createTable({ name: modelName, file: where.file, line: where.line, column: where.column });
  table.orm = 'sequelize';
  table.complete = true;
  return table;
}

// sequelize-typescript: `@Index`, `@Index('name')` or `@Index({ name, unique })`; one name across
// properties is one index.
function decoratorIndex(
  groups: Map<string | symbol, SchemaIndex>,
  decorator: DecoratorCall,
  column: string,
  unique: boolean,
  line: number | undefined,
): void {
  const [argument] = decorator.args;
  const options = argument && ts.skipOuterExpressions(argument);
  const name = stringValue(options) ?? stringValue(objectProperty(options, 'name'));
  const key = name ?? Symbol(column);
  let index = groups.get(key);
  if (!index) {
    const isUnique = unique || isTrue(objectProperty(options, 'unique'));
    index = createIndex({ name, keys: [], unique: isUnique, line });
    // The source tells apart an `@Index` and a `@Unique` on one column, which report on the same
    // line.
    index.source = `@${decorator.name}`;
    if (unique) index.constraint = true;
    groups.set(key, index);
  }
  const using = objectProperty(options, 'using') ?? objectProperty(options, 'method');
  if (using) index.method = stringValue(using)?.toLowerCase() ?? 'unknown';
  const where = objectProperty(options, 'where');
  if (where) index.predicate = where.getText();
  index.keys.push({ column });
}

function readDecoratedProperty(
  table: SchemaTable,
  member: ClassElement,
  groups: Map<string | symbol, SchemaIndex>,
  checker: CheckerAdapter,
): void {
  if (!ts.isPropertyDeclaration(member) || !member.name || !ts.isIdentifier(member.name)) return;
  const decorators = decoratorsOf(member)
    .map(decoratorCall)
    .filter(
      (decorator): decorator is DecoratorCall =>
        decorator !== undefined && declaredInPackage(decorator.callee, checker, sequelizePackages),
    );
  const columnDecorator = decorators.find((decorator) => decorator.name === 'Column');
  if (!columnDecorator) return;
  const name = member.name.text;
  const options = columnDecorator.args[0] && ts.skipOuterExpressions(columnDecorator.args[0]);
  const typeName =
    dataTypeName(options) ?? (member.type?.kind === ts.SyntaxKind.BooleanKeyword ? 'boolean' : undefined);
  const column = addColumn(table, {
    name,
    dbName: stringValue(objectProperty(options, 'field')),
    type: columnKind(typeName),
    node: member.name,
  });
  if (hasGetterOption(options)) column.getter = true;
  const line = column.line;
  const names = new Set(decorators.map((decorator) => decorator.name));
  if (names.has('PrimaryKey') || isTrue(objectProperty(options, 'primaryKey'))) {
    table.indexes.push(createIndex({ keys: [{ column: name }], unique: true, primary: true, line }));
  }
  addColumnUnique(groups, column, objectProperty(options, 'unique'));
  for (const decorator of decorators) {
    if (decorator.name === 'Index' || decorator.name === 'Unique') {
      decoratorIndex(groups, decorator, name, decorator.name === 'Unique', line);
    } else if (decorator.name === 'ForeignKey') {
      const target = decorator.args[0] && ts.skipOuterExpressions(decorator.args[0]);
      const body = target && ts.isArrowFunction(target) ? ts.skipOuterExpressions(target.body) : undefined;
      column.foreignKey = { table: body && ts.isIdentifier(body) ? body.text : '', column: 'id' };
    }
  }
}

function tableDecorator(declaration: ClassDeclaration, checker: CheckerAdapter): DecoratorCall | undefined {
  return decoratorsOf(declaration)
    .map(decoratorCall)
    .find(
      (decorator) =>
        decorator?.name === 'Table' && declaredInPackage(decorator.callee, checker, ['sequelize-typescript']),
    );
}

function decoratedTable(
  declaration: ClassDeclaration,
  className: Identifier,
  decorator: DecoratorCall,
  checker: CheckerAdapter,
): SchemaTable {
  const table = newTable(className, className.text);
  const options = decorator.args[0] && ts.skipOuterExpressions(decorator.args[0]);
  applyOptions(table, options && ts.isObjectLiteralExpression(options) ? options : undefined, className.text);
  const groups = new Map<string | symbol, SchemaIndex>();
  for (const member of declaration.members) readDecoratedProperty(table, member, groups, checker);
  table.indexes.push(...groups.values());
  return finishTable(table);
}

// Attribute objects of Model.init and sequelize.define: `{ email: { type, unique: true, field: 'e'
// } }`.
function readAttributes(table: SchemaTable, attributes: ObjectLiteralExpression | undefined): void {
  if (!attributes || !ts.isObjectLiteralExpression(attributes)) {
    table.complete = false;
    return;
  }
  const groups = new Map<string | symbol, SchemaIndex>();
  for (const property of attributes.properties) {
    const name = propertyName(property);
    if (!name || !ts.isPropertyAssignment(property)) {
      table.complete = false;
      continue;
    }
    const value = ts.skipOuterExpressions(property.initializer);
    const options = ts.isObjectLiteralExpression(value) ? value : undefined;
    const column = addColumn(table, {
      name,
      dbName: stringValue(objectProperty(options, 'field')),
      type: columnKind(dataTypeName(value)),
      node: property.name,
    });
    if (hasGetterOption(options)) column.getter = true;
    if (isTrue(objectProperty(options, 'primaryKey'))) {
      table.indexes.push(createIndex({ keys: [{ column: name }], unique: true, primary: true, line: column.line }));
    }
    const unique = options && effectiveProperty(options, 'unique', { guardSpreadGetters: true });
    if (unique) {
      const option =
        unique !== 'unknown' && ts.isPropertyAssignment(unique)
          ? ts.skipOuterExpressions(unique.initializer)
          : undefined;
      if (isTrue(option) || stringValue(option)) addColumnUnique(groups, column, option);
      else if (option?.kind !== ts.SyntaxKind.FalseKeyword) table.complete = false;
    }
    const references = objectProperty(options, 'references');
    if (references) {
      const model = objectProperty(references, 'model');
      const target = stringValue(model) ?? (model && ts.isIdentifier(model) ? model.text : '');
      column.foreignKey = { table: target, column: stringValue(objectProperty(references, 'key')) ?? 'id' };
    }
  }
  table.indexes.push(...groups.values());
}

function argumentObject(node: Node | undefined): ObjectLiteralExpression | undefined {
  const value = node && ts.skipOuterExpressions(node);
  return value && ts.isObjectLiteralExpression(value) ? value : undefined;
}

function directSetupStatement(call: CallExpression): boolean {
  const statement = outermostExpression(call).parent;
  if (!ts.isExpressionStatement(statement)) return false;
  const scope = statement.parent;
  if (ts.isSourceFile(scope)) return true;
  if (!ts.isBlock(scope)) return false;
  const setup = scope.parent;
  if (ts.isFunctionDeclaration(setup)) return ts.isSourceFile(setup.parent);
  if (!ts.isArrowFunction(setup) && !ts.isFunctionExpression(setup)) return false;
  const variable = setup.parent;
  return (
    ts.isVariableDeclaration(variable) &&
    ts.isVariableDeclarationList(variable.parent) &&
    ts.isVariableStatement(variable.parent.parent) &&
    ts.isSourceFile(variable.parent.parent.parent)
  );
}

// Models may register their attributes in an exported setup function. Only accept
// direct statements so a conditional choice of schemas stays unknown.
function initializedTable(
  declaration: ClassDeclaration,
  className: Identifier,
  checker: CheckerAdapter,
): SchemaTable | undefined {
  const name = className.text;
  const source = declaration.getSourceFile();
  let init: CallExpression | undefined;
  // An initializer in a branch cannot establish a schema, but can invalidate
  // a seemingly unconditional initializer on the fall-through path.
  for (const reference of referencesOf(className, source, checker)) {
    const receiver = outermostExpression(reference);
    const access = receiver.parent;
    if (
      (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) ||
      access.expression !== receiver ||
      staticMemberName(access) !== 'init'
    )
      continue;
    const callee = outermostExpression(access);
    const call = callee.parent;
    if (!ts.isCallExpression(call) || call.expression !== callee) continue;
    if (init || access.questionDotToken || call.questionDotToken || !directSetupStatement(call)) return;
    init = call;
  }
  if (!init) return;
  const options = argumentObject(init.arguments[1]);
  const table = newTable(className, stringValue(objectProperty(options, 'modelName')) ?? name);
  readAttributes(table, argumentObject(init.arguments[0]));
  applyOptions(table, options, table.name);
  return finishTable(table);
}

function definedTable(call: CallExpression): SchemaTable | undefined {
  const modelName = stringValue(call.arguments[0]);
  if (!modelName) return;
  const table = newTable(call, modelName);
  readAttributes(table, argumentObject(call.arguments[1]));
  applyOptions(table, argumentObject(call.arguments[2]), modelName);
  return finishTable(table);
}

function buildTable(declaration: Node, checker: CheckerAdapter): SchemaTable | undefined {
  if (ts.isClassDeclaration(declaration) && declaration.name) {
    const decorator = tableDecorator(declaration, checker);
    return decorator
      ? decoratedTable(declaration, declaration.name, decorator, checker)
      : initializedTable(declaration, declaration.name, checker);
  }
  if (
    ts.isCallExpression(declaration) &&
    calleeName(declaration) === 'define' &&
    declaredInPackage(declaration.expression, checker, sequelizePackages)
  ) {
    return definedTable(declaration);
  }
}

function tableForDeclaration(declaration: Node, checker: CheckerAdapter): SchemaTable | undefined {
  const tables = tableCache(checker);
  if (!tables.has(declaration)) tables.set(declaration, buildTable(declaration, checker));
  return tables.get(declaration);
}

export function sequelizeDefinition(call: CallExpression, checker: CheckerAdapter): SchemaTable | undefined {
  const method = calleeName(call);
  if (method === 'define') return tableForDeclaration(call, checker);
  if (
    method === 'init' &&
    ts.isPropertyAccessExpression(call.expression) &&
    declaredInPackage(call.expression, checker, sequelizePackages)
  ) {
    return sequelizeTableOf(call.expression.expression, checker);
  }
}

// `User` in `User.findAll(...)` -> the table its class or `sequelize.define(...)` declares.
function sequelizeTableOf(expression: Expression | undefined, checker: CheckerAdapter): SchemaTable | undefined {
  const value = expression && ts.skipOuterExpressions(expression);
  if (!value || (!ts.isIdentifier(value) && !ts.isPropertyAccessExpression(value))) return;
  const declaration =
    resolvedSymbol(value, checker)?.declarations?.find(ts.isClassDeclaration) ?? initializerOf(value, checker);
  if (!declaration) return;
  return tableForDeclaration(declaration, checker);
}

export { sequelizeTableOf };
