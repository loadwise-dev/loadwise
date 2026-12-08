import { ts } from '../engine/compiler.js';
import {
  effectiveProperty,
  importedMember,
  resolveImportedBinding,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type { Expression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

export const sequelizePackages = ['sequelize', 'sequelize-typescript', '@sequelize/core'];
const numericAttributes = new Set(['TINYINT', 'SMALLINT', 'MEDIUMINT', 'INTEGER', 'FLOAT', 'DOUBLE', 'REAL']);
const scalarAttributes = new Set([
  ...numericAttributes,
  'BIGINT',
  'DECIMAL',
  'STRING',
  'CHAR',
  'TEXT',
  'BOOLEAN',
  'DATE',
  'DATEONLY',
  'UUID',
  'ENUM',
]);

function legacyTypeConstructor(binding: ReturnType<typeof resolveImportedBinding>): boolean {
  return (
    (binding?.module === 'sequelize' && (binding.exported === 'Sequelize' || binding.exported === 'default')) ||
    (binding?.module === 'sequelize-typescript' && binding.exported === 'Sequelize')
  );
}

function hasSequelizeDataTypes(owner: Expression, checker: CheckerAdapter): boolean {
  const binding = resolveImportedBinding(owner, checker) ?? importedMember(owner, checker);
  if (legacyTypeConstructor(binding)) return true;
  if (
    binding?.module &&
    sequelizePackages.includes(binding.module) &&
    (binding.exported === 'DataTypes' || binding.exported === 'DataType')
  )
    return true;
  if (
    (!ts.isPropertyAccessExpression(owner) && !ts.isElementAccessExpression(owner)) ||
    staticMemberName(owner) !== 'DataTypes'
  )
    return false;
  const constructor = unwrapExpression(owner.expression);
  const origin = resolveImportedBinding(constructor, checker) ?? importedMember(constructor, checker);
  return legacyTypeConstructor(origin);
}

function sequelizeDataType(type: Expression, checker: CheckerAdapter): string | undefined {
  let current = type;
  let hasNumericModifier = false;
  while (true) {
    const member = ts.isCallExpression(current) ? unwrapExpression(current.expression) : current;
    if (!ts.isPropertyAccessExpression(member) && !ts.isElementAccessExpression(member)) return;
    const name = staticMemberName(member);
    if (!name) return;
    const owner = unwrapExpression(member.expression);
    if (name === 'UNSIGNED' || name === 'ZEROFILL') {
      if (ts.isCallExpression(current)) return;
      hasNumericModifier = true;
      current = owner;
      continue;
    }
    if (hasNumericModifier && !numericAttributes.has(name) && name !== 'BIGINT' && name !== 'DECIMAL') return;
    if (hasSequelizeDataTypes(owner, checker)) return name;
    return;
  }
}

export function attributeKind(attribute: Expression | undefined, checker: CheckerAdapter): string | undefined {
  const property =
    attribute && ts.isObjectLiteralExpression(attribute) ? effectiveProperty(attribute, 'type') : undefined;
  if (property && (property === 'unknown' || !ts.isPropertyAssignment(property))) return;
  const type = property ? unwrapExpression(property.initializer) : attribute;
  if (type) return sequelizeDataType(type, checker);
}

export function isScalarAttribute(
  attribute: Expression | undefined,
  numeric: boolean,
  checker: CheckerAdapter,
): boolean {
  const kind = attributeKind(attribute, checker);
  return kind !== undefined && (numeric ? numericAttributes : scalarAttributes).has(kind);
}
