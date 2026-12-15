// The filters that keep an ORM list query to one row or to a list of ids: a unique key matched
// against a single value, or a unique key matched against a list whose length decides the rows.
import { ts } from '../../shared/analysis/compiler.js';
import { unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import { isIdListOperator } from './unbounded-list-chain.js';
import { declaredInPackage, propertyName } from '../schema/ts-helpers.js';
import { drizzleColumn } from '../schema/drizzle-schema.js';
import type { CallExpression, Expression, ObjectLiteralElementLike } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { SchemaTable } from '../types/schema-model.js';

const TYPEORM_PACKAGES = ['typeorm'];
const DRIZZLE_PACKAGES = ['drizzle-orm'];

function isUniqueColumn(table: SchemaTable | undefined, name: string): boolean {
  if (!table) return name === 'id';
  return table.indexes.some(
    (index) =>
      index.unique && index.predicate === undefined && index.keys.length === 1 && index.keys[0].column === name,
  );
}

// A fixed-size literal list or a single value; an `in` over a variable can hold any number of ids.
// Among TypeORM's operators only `Equal` and `In` over a literal pin values: `MoreThan(cursor)` or
// `Not(id)` match most of the table.
function isBoundedValue(value: Expression, checker: CheckerAdapter): boolean {
  const node = unwrap(value);
  if (ts.isArrayLiteralExpression(node)) return true;
  if (ts.isObjectLiteralExpression(node)) {
    return node.properties.some((property) => {
      if (!ts.isPropertyAssignment(property)) return false;
      const name = propertyName(property);
      return name === 'equals' || (name === 'in' && ts.isArrayLiteralExpression(unwrap(property.initializer)));
    });
  }
  if (ts.isCallExpression(node) && ts.isIdentifier(node.expression)) {
    const [argument] = node.arguments;
    if (node.expression.text === 'In') return !!argument && ts.isArrayLiteralExpression(unwrap(argument));
    if (declaredInPackage(node.expression, checker, TYPEORM_PACKAGES)) return node.expression.text === 'Equal';
  }
  return true;
}

// `id: { in: ids }`, `_id: { $in: ids }`, `id: { [Op.in]: ids }` and `id: In(ids)`: the list a
// unique column is matched against. Such a query returns at most as many rows as the list holds.
function idListOf(filter: Expression | undefined, table: SchemaTable | undefined): Expression | undefined {
  const literal = unwrap(filter);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return;
  for (const property of literal.properties) {
    const name = ts.isPropertyAssignment(property) && propertyName(property);
    if (!name || !(name === '_id' || isUniqueColumn(table, name))) continue;
    const value = unwrap(property.initializer);
    if (ts.isCallExpression(value) && ts.isIdentifier(value.expression) && value.expression.text === 'In') {
      return value.arguments[0];
    }
    const operator = ts.isObjectLiteralExpression(value) ? value.properties.find(isIdListOperator) : undefined;
    if (operator && ts.isPropertyAssignment(operator)) return operator.initializer;
  }
}

function pinsUniqueRow(
  where: Expression | undefined,
  table: SchemaTable | undefined,
  checker: CheckerAdapter,
): boolean {
  const filter = unwrap(where);
  if (!filter || !ts.isObjectLiteralExpression(filter)) return false;
  return filter.properties.some((property) => {
    if (ts.isShorthandPropertyAssignment(property)) return isUniqueColumn(table, property.name.text);
    if (!ts.isPropertyAssignment(property)) return false;
    const name = propertyName(property);
    return !!name && isUniqueColumn(table, name) && isBoundedValue(property.initializer, checker);
  });
}

function idPropertyValue(property: ObjectLiteralElementLike): Expression | undefined {
  if (ts.isShorthandPropertyAssignment(property)) return property.name.text === 'id' ? property.name : undefined;
  if (ts.isPropertyAssignment(property) && propertyName(property) === 'id') return property.initializer;
}

// Sequelize turns an array value into `IN (...)`, so `where: { id: ids }` matches as many rows as
// the array holds, the same as `[Op.in]: ids`. A literal array has a fixed size.
function sequelizeArrayIdList(where: Expression | undefined, checker: CheckerAdapter): Expression | undefined {
  const filter = unwrap(where);
  if (!filter || !ts.isObjectLiteralExpression(filter)) return;
  return filter.properties
    .map(idPropertyValue)
    .find(
      (value): value is Expression =>
        !!value && !ts.isArrayLiteralExpression(unwrap(value)) && checker.isArrayType(checker.getTypeAtLocation(value)),
    );
}

function drizzleConditionPins(condition: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(condition) || !ts.isIdentifier(condition.expression)) return false;
  // Every conjunct of `and(...)` holds, so one that pins the row pins the result; `or` does not.
  if (condition.expression.text === 'and' && declaredInPackage(condition.expression, checker, DRIZZLE_PACKAGES)) {
    return condition.arguments.some((conjunct) => drizzleConditionPins(unwrap(conjunct), checker));
  }
  if (condition.expression.text !== 'eq' || !condition.arguments[0]) return false;
  const reference = drizzleColumn(condition.arguments[0], checker);
  return reference ? isUniqueColumn(reference.table, reference.column) : false;
}

function drizzlePinsUniqueRow(whereCall: CallExpression | undefined, checker: CheckerAdapter): boolean {
  const condition = whereCall && unwrap(whereCall.arguments[0]);
  return !!condition && drizzleConditionPins(condition, checker);
}

// `inArray(users.id, ids)`: the list of ids a unique column is matched against.
function drizzleIdList(whereCall: CallExpression | undefined, checker: CheckerAdapter): Expression | undefined {
  const condition = whereCall && unwrap(whereCall.arguments[0]);
  return condition && drizzleConditionIdList(condition, checker);
}

function drizzleConditionIdList(condition: Expression, checker: CheckerAdapter): Expression | undefined {
  if (!ts.isCallExpression(condition) || !ts.isIdentifier(condition.expression)) return;
  if (condition.expression.text !== 'inArray' || condition.arguments.length < 2) return;
  const reference = drizzleColumn(condition.arguments[0], checker);
  return reference && isUniqueColumn(reference.table, reference.column) ? condition.arguments[1] : undefined;
}

export {
  drizzleConditionPins,
  drizzleConditionIdList,
  drizzleIdList,
  drizzlePinsUniqueRow,
  idListOf,
  isBoundedValue,
  isUniqueColumn,
  pinsUniqueRow,
  sequelizeArrayIdList,
};
