import { ts } from '../../shared/analysis/compiler.js';
import { allDefined, createTable, createColumn, createIndex } from './model.js';
import {
  schemaCache,
  declaredInPackage,
  calleeName,
  initializerOf,
  resolvedSymbol,
  stringValue,
  propertyName,
  objectProperty,
  location,
} from './ts-helpers.js';
import type { CallExpression, Expression, Node, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { SchemaIndex, SchemaIndexKey, SchemaTable } from '../types/schema-model.js';

const mongoosePackages = ['mongoose'];
const keyMethods: Record<string, string> = { text: 'text', hashed: 'hash', '2dsphere': 'geo', '2d': 'geo' };
const tableCache = schemaCache();

function isTrue(node: Node | undefined): boolean {
  return node?.kind === ts.SyntaxKind.TrueKeyword;
}

// Mongoose's default collection name: lower-cased and pluralized.
function collectionName(modelName: string): string {
  const lower = modelName.toLowerCase();
  if (/[^aeiou]y$/.test(lower)) return lower.slice(0, -1) + 'ies';
  return /(?:s|x|z|ch|sh)$/.test(lower) ? lower + 'es' : lower + 's';
}

function typeName(node: Node | undefined): string {
  const value = node && ts.skipOuterExpressions(node);
  if (!value) return 'unknown';
  if (ts.isIdentifier(value)) return value.text.toLowerCase();
  if (ts.isPropertyAccessExpression(value)) return value.name.text.toLowerCase();
  if (ts.isArrayLiteralExpression(value)) return 'array';
  return 'unknown';
}

function isIndexDirection(node: Node | undefined): boolean {
  if (!node) return false;
  const value = ts.skipOuterExpressions(node);
  if (ts.isNumericLiteral(value)) return value.text === '1';
  return (
    ts.isPrefixUnaryExpression(value) &&
    value.operator === ts.SyntaxKind.MinusToken &&
    ts.isNumericLiteral(value.operand) &&
    value.operand.text === '1'
  );
}

function fieldIndex(name: string, options: ObjectLiteralExpression, line: number): SchemaIndex | undefined {
  const index = objectProperty(options, 'index');
  const unique = isTrue(objectProperty(options, 'unique')) || isTrue(objectProperty(index, 'unique'));
  const special = stringValue(index);
  if (special) return createIndex({ keys: [{ column: name }], method: keyMethods[special] ?? special, line });
  // `index: 1` / `index: -1` name a direction, and `expires` makes a TTL index: both index the field.
  const expires = objectProperty(options, 'expires') !== undefined;
  if (unique || isTrue(index) || isIndexDirection(index) || expires || (index && ts.isObjectLiteralExpression(index))) {
    const partial = objectProperty(index, 'partialFilterExpression');
    return createIndex({ keys: [{ column: name }], unique, predicate: partial?.getText(), line });
  }
  if (isTrue(objectProperty(options, 'text'))) return createIndex({ keys: [{ column: name }], method: 'text', line });
}

function readFields(table: SchemaTable, definition: ObjectLiteralExpression, prefix = ''): void {
  for (const property of definition.properties) {
    const field = propertyName(property);
    if (!field || !ts.isPropertyAssignment(property)) {
      table.complete = false;
      continue;
    }
    const name = prefix + field;
    let value: Expression = ts.skipOuterExpressions(property.initializer);
    // `tags: [{ type: String, index: true }]` indexes each array element.
    if (ts.isArrayLiteralExpression(value) && value.elements.length === 1) {
      value = ts.skipOuterExpressions(value.elements[0]);
    }
    const options = ts.isObjectLiteralExpression(value) ? value : undefined;
    // An object without `type` is a nested path; its own fields are not top-level columns.
    if (options && !objectProperty(options, 'type')) {
      readFields(table, options, name + '.');
      continue;
    }
    const kind =
      options && objectProperty(options, 'enum') ? 'enum' : typeName(options ? objectProperty(options, 'type') : value);
    const where = location(property.name);
    table.columns.set(
      name,
      createColumn({ name, type: kind, file: where.file, line: where.line, column: where.column }),
    );
    const index = options && fieldIndex(name, options, where.line);
    if (index) table.indexes.push(index);
  }
}

// `{ tenantId: 1, createdAt: -1 }` -> keys; a text or geo key makes the whole index that method.
function schemaIndex(call: CallExpression): SchemaIndex | undefined {
  const spec = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!spec || !ts.isObjectLiteralExpression(spec)) return;
  let method = 'btree';
  const keys = spec.properties.map((property) => {
    const column = propertyName(property);
    if (!column || !ts.isPropertyAssignment(property)) return;
    const value = ts.skipOuterExpressions(property.initializer);
    const special = stringValue(value);
    if (special) method = keyMethods[special] ?? special;
    const negative = ts.isPrefixUnaryExpression(value) && value.operator === ts.SyntaxKind.MinusToken;
    const key: SchemaIndexKey = negative ? { column, direction: 'desc' } : { column };
    return key;
  });
  if (!keys.length || !allDefined(keys)) return;
  const options = call.arguments[1] && ts.skipOuterExpressions(call.arguments[1]);
  const partial = objectProperty(options, 'partialFilterExpression');
  return createIndex({
    name: stringValue(objectProperty(options, 'name')),
    keys,
    unique: isTrue(objectProperty(options, 'unique')),
    method,
    predicate: partial ? partial.getText() : undefined,
    line: location(call).line,
  });
}

function applySchemaCall(table: SchemaTable, call: CallExpression): void {
  if (!ts.isPropertyAccessExpression(call.expression)) return;
  const method = call.expression.name.text;
  if (method === 'index') {
    const index = schemaIndex(call);
    if (index) table.indexes.push(index);
    else table.complete = false;
  } else if (method === 'add') table.complete = false;
  else if (method === 'plugin') table.plugins = true;
}

// Read fluent calls in the block declaring this schema. A same-named variable in
// another factory is a different schema.
function readSchemaStatements(table: SchemaTable, declaration: Node, schemaName: string): void {
  const scope = declaration.parent.parent.parent;
  if (!ts.isBlock(scope) && !ts.isSourceFile(scope)) return;
  for (const statement of scope.statements) {
    if (!ts.isExpressionStatement(statement)) continue;
    const calls: CallExpression[] = [];
    let receiver = ts.skipOuterExpressions(statement.expression);
    while (ts.isCallExpression(receiver) && ts.isPropertyAccessExpression(receiver.expression)) {
      calls.push(receiver);
      receiver = ts.skipOuterExpressions(receiver.expression.expression);
    }
    if (!ts.isIdentifier(receiver) || receiver.text !== schemaName) continue;
    if (
      calls.length > 1 &&
      calls.some((call) => !ts.isPropertyAccessExpression(call.expression) || call.expression.name.text !== 'index')
    )
      continue;
    for (const call of calls.reverse()) applySchemaCall(table, call);
  }
}

function isExported(declaration: Node): boolean {
  const statement = declaration.parent?.parent;
  return Boolean(
    statement &&
    ts.isVariableStatement(statement) &&
    statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword),
  );
}

function buildTable(modelCall: CallExpression, checker: CheckerAdapter): SchemaTable | undefined {
  const modelName = stringValue(modelCall.arguments[0]);
  const schemaReference = modelCall.arguments[1] && ts.skipOuterExpressions(modelCall.arguments[1]);
  if (!modelName || !schemaReference || !ts.isIdentifier(schemaReference)) return;
  const construction = initializerOf(schemaReference, checker);
  if (!construction || !ts.isNewExpression(construction)) return;
  if (!declaredInPackage(construction.expression, checker, mongoosePackages)) return;
  const definition = construction.arguments?.[0] && ts.skipOuterExpressions(construction.arguments[0]);
  if (!definition || !ts.isObjectLiteralExpression(definition)) return;
  const declaration = resolvedSymbol(schemaReference, checker)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  const options = construction.arguments?.[1] && ts.skipOuterExpressions(construction.arguments[1]);
  const where = location(declaration.name);
  const table = createTable({
    name: modelName,
    dbName:
      stringValue(modelCall.arguments[2]) ??
      stringValue(objectProperty(options, 'collection')) ??
      collectionName(modelName),
    dialect: 'mongo',
    file: where.file,
    line: where.line,
    column: where.column,
  });
  table.orm = 'mongoose';
  table.schemaName = declaration.name.text;
  table.complete = !isExported(declaration);
  table.columns.set('_id', createColumn({ name: '_id', type: 'objectid' }));
  table.indexes.push(createIndex({ keys: [{ column: '_id' }], unique: true, primary: true }));
  readFields(table, definition);
  const timestamps = objectProperty(options, 'timestamps');
  if (timestamps && timestamps.kind !== ts.SyntaxKind.FalseKeyword) {
    for (const name of ['createdAt', 'updatedAt']) {
      if (!table.columns.has(name)) table.columns.set(name, createColumn({ name, type: 'date' }));
    }
  }
  readSchemaStatements(table, declaration, declaration.name.text);
  for (const index of table.indexes) index.file = where.file;
  return table;
}

// `AuditLog` in `AuditLog.find(...)` -> the collection `mongoose.model('AuditLog', schema)`
// declares.
function mongooseTableOf(expression: Expression | undefined, checker: CheckerAdapter): SchemaTable | undefined {
  const value = expression && ts.skipOuterExpressions(expression);
  if (!value || (!ts.isIdentifier(value) && !ts.isPropertyAccessExpression(value))) return;
  const call = initializerOf(value, checker);
  if (!call || !ts.isCallExpression(call) || calleeName(call) !== 'model') return;
  if (!declaredInPackage(call.expression, checker, mongoosePackages)) return;
  const tables = tableCache(checker);
  if (!tables.has(call)) tables.set(call, buildTable(call, checker));
  return tables.get(call);
}

export { mongooseTableOf };
