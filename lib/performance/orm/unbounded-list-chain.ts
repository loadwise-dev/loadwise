import { ts } from '../../shared/analysis/compiler.js';
import { propertyName } from '../schema/ts-helpers.js';
import type { ObjectLiteralElementLike } from 'typescript';

// Query steps that keep a Mongoose find() a list of documents; `limit` among them bounds it.
export const MONGOOSE_CHAIN_STEPS = new Set([
  'sort',
  'select',
  'lean',
  'populate',
  'skip',
  'limit',
  'exec',
  'where',
  'session',
  'collation',
  'hint',
  'maxTimeMS',
  'read',
  'batchSize',
  'setOptions',
]);

const ID_LIST_OPERATORS = new Set(['in', '$in']);

export function isIdListOperator(property: ObjectLiteralElementLike): boolean {
  if (!ts.isPropertyAssignment(property)) return false;
  const name = propertyName(property);
  if (name) return ID_LIST_OPERATORS.has(name);
  return ts.isComputedPropertyName(property.name) && property.name.expression.getText().endsWith('.in');
}
