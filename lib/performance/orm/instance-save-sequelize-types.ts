import { ts } from '../../shared/analysis/compiler.js';
import {
  constInitializer,
  effectiveProperty,
  importedMember,
  resolveImportedBinding,
  resolveRequiredModule,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { SEQUELIZE_PACKAGES } from './sequelize-packages.js';
import type { Expression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

export const sequelizePackages = SEQUELIZE_PACKAGES;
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

const maxAliasDepth = 8;

function legacyTypeConstructor(binding: ReturnType<typeof resolveImportedBinding>): boolean {
  return (
    (binding?.module === 'sequelize' && (binding.exported === 'Sequelize' || binding.exported === 'default')) ||
    (binding?.module === 'sequelize-typescript' && binding.exported === 'Sequelize')
  );
}

function unwrapConstAlias(owner: Expression, checker: CheckerAdapter): Expression {
  let current = unwrapExpression(owner);
  const visited = new Set<Expression>();
  while (ts.isIdentifier(current)) {
    if (visited.has(current) || visited.size >= maxAliasDepth) return current;
    visited.add(current);
    const initializer = constInitializer(current, checker);
    if (!initializer) return current;
    current = initializer;
  }
  return current;
}

function isRequiredSequelizeConstructor(owner: Expression, checker: CheckerAdapter): boolean {
  return resolveRequiredModule(unwrapConstAlias(owner, checker), checker)?.module === 'sequelize';
}

function sequelizeBinding(owner: Expression, checker: CheckerAdapter): ReturnType<typeof resolveImportedBinding> {
  const binding = resolveImportedBinding(owner, checker) ?? importedMember(owner, checker);
  if (binding) return binding;
  if (!ts.isPropertyAccessExpression(owner) && !ts.isElementAccessExpression(owner)) return;
  const required = resolveRequiredModule(unwrapExpression(owner.expression), checker);
  const member = staticMemberName(owner);
  if (required && member !== undefined) return { module: required.module, exported: member };
}

function hasSequelizeDataTypes(owner: Expression, checker: CheckerAdapter): boolean {
  const resolved = unwrapConstAlias(owner, checker);
  const binding =
    sequelizeBinding(owner, checker) ?? (resolved !== owner ? sequelizeBinding(resolved, checker) : undefined);
  if (legacyTypeConstructor(binding) || isRequiredSequelizeConstructor(resolved, checker)) return true;
  if (
    binding?.module &&
    sequelizePackages.includes(binding.module) &&
    (binding.exported === 'DataTypes' || binding.exported === 'DataType')
  )
    return true;
  if (
    (!ts.isPropertyAccessExpression(resolved) && !ts.isElementAccessExpression(resolved)) ||
    staticMemberName(resolved) !== 'DataTypes'
  )
    return false;
  const constructor = unwrapExpression(resolved.expression);
  const origin = sequelizeBinding(constructor, checker);
  return legacyTypeConstructor(origin) || isRequiredSequelizeConstructor(constructor, checker);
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
