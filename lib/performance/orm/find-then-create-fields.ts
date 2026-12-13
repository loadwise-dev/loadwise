import { ts } from '../../shared/analysis/compiler.js';
import { declaredInPackage, propertyName } from '../schema/ts-helpers.js';
import type {
  CallExpression,
  Expression,
  MemberName,
  Node,
  PropertyAssignment,
  ShorthandPropertyAssignment,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { SchemaTable } from '../types/schema-model.js';

type ObjectFieldAssignment = PropertyAssignment | ShorthandPropertyAssignment;

// Field name to the normalized text of the value it is looked up or created with.
type FieldValues = Map<string, string>;

/** The library a lookup or insert goes through; it picks the fix the finding suggests. */
type FindCreateLibrary =
  'prisma' | 'typeorm' | 'sequelize' | 'mongoose' | 'mongodb' | 'mikro-orm' | 'knex' | 'kysely' | 'objection' | 'redis';

/** A lookup call that pins one row (or key) by equality on the listed fields. */
interface LookupSite {
  library: FindCreateLibrary;
  model: string;
  table: SchemaTable | undefined;
  call: CallExpression;
  method: string;
  fields: FieldValues;
}

/** An insert call and the fields it writes. */
interface CreationSite {
  library: FindCreateLibrary;
  model: string;
  table: SchemaTable | undefined;
  node: MemberName;
  method: string;
  fields: FieldValues;
}

const logicalFilters = new Set(['AND', 'OR', 'NOT']);

function normalized(node: Node): string {
  return node.getText().replaceAll(/\s+/g, '');
}

// `{ email, name: dto.name }` as name -> value text; undefined when a spread or method could hide
// the key.
function objectFields(
  literal: Expression | undefined,
  valueOf: (property: ObjectFieldAssignment) => string | undefined,
): FieldValues | undefined {
  if (!literal || !ts.isObjectLiteralExpression(literal)) return;
  const fields: FieldValues = new Map();
  for (const property of literal.properties) {
    if (!ts.isShorthandPropertyAssignment(property) && !ts.isPropertyAssignment(property)) return;
    const name = propertyName(property);
    if (!name) return;
    const value = valueOf(property);
    if (value === undefined) return;
    fields.set(name, value);
  }
  return fields.size > 0 ? fields : undefined;
}

const plainValue = (property: ObjectFieldAssignment): string =>
  ts.isShorthandPropertyAssignment(property) ? property.name.text : normalized(property.initializer);

// An equality filter: a plain value, or `{ equals: value }`. Operators and nested filters do not
// pin one row.
function equalityValue(property: ObjectFieldAssignment, checker: CheckerAdapter): string | undefined {
  if (ts.isShorthandPropertyAssignment(property)) return property.name.text;
  const value = ts.skipOuterExpressions(property.initializer);
  if (ts.isObjectLiteralExpression(value)) {
    const [only] = value.properties;
    const isEquals = value.properties.length === 1 && ts.isPropertyAssignment(only) && propertyName(only) === 'equals';
    return isEquals ? normalized(only.initializer) : undefined;
  }
  if (ts.isArrayLiteralExpression(value)) return;
  if (
    ts.isCallExpression(value) &&
    ts.isIdentifier(value.expression) &&
    declaredInPackage(value.expression, checker, ['typeorm'])
  )
    return;
  return normalized(value);
}

// Logical operators (`OR`, Mongo `$or`) widen the match, so they do not pin one row.
function whereFields(literal: Expression | undefined, checker: CheckerAdapter): FieldValues | undefined {
  const fields = objectFields(literal, (property) => equalityValue(property, checker));
  return fields && ![...fields.keys()].some((name) => logicalFilters.has(name) || name.startsWith('$'))
    ? fields
    : undefined;
}

function optionProperty(options: Expression | undefined, name: string): Expression | undefined {
  const literal = options && ts.skipOuterExpressions(options);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return;
  // A spread may override the option, so its value is unknown.
  if (literal.properties.some(ts.isSpreadAssignment)) return;
  const found = literal.properties.find(
    (property): property is PropertyAssignment => ts.isPropertyAssignment(property) && propertyName(property) === name,
  );
  return found && ts.skipOuterExpressions(found.initializer);
}

export { normalized, objectFields, plainValue, whereFields, optionProperty };
export type { FieldValues, FindCreateLibrary, LookupSite, CreationSite };
