import { ts } from '../engine/compiler.js';
import { declaredInPackage, initializerOf, stringValue } from '../schema/ts-helpers.js';
import { effectiveProperty, resolveImportedBinding, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import type { Expression, Node, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter, ProgramAdapter } from '../../shared/types.js';

const sequelizePackages = ['sequelize', 'sequelize-typescript', '@sequelize/core'];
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

function sequelizeAttributes(model: Expression, checker: CheckerAdapter): ObjectLiteralExpression | undefined {
  const declaration = initializerOf(model, checker);
  if (!declaration) return;
  if (!ts.isClassDeclaration(declaration)) {
    if (!ts.isCallExpression(declaration) || !ts.isPropertyAccessExpression(declaration.expression)) return;
    if (
      declaration.expression.name.text !== 'define' ||
      !declaredInPackage(declaration.expression, checker, sequelizePackages)
    )
      return;
    const attributes = unwrapExpression(declaration.arguments[1]);
    return attributes && ts.isObjectLiteralExpression(attributes) ? attributes : undefined;
  }
  for (const statement of declaration.getSourceFile().statements) {
    if (!ts.isExpressionStatement(statement)) continue;
    const call = unwrapExpression(statement.expression);
    if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) continue;
    const { name, expression } = call.expression;
    if (name.text !== 'init' || initializerOf(expression, checker) !== declaration) continue;
    const attributes = unwrapExpression(call.arguments[0]);
    return attributes && ts.isObjectLiteralExpression(attributes) ? attributes : undefined;
  }
}

function attributeKind(attribute: Expression | undefined, checker: CheckerAdapter): string | undefined {
  const property =
    attribute && ts.isObjectLiteralExpression(attribute) ? effectiveProperty(attribute, 'type') : undefined;
  if (property && (property === 'unknown' || !ts.isPropertyAssignment(property))) return;
  const type = property ? unwrapExpression(property.initializer) : attribute;
  const expression = type && (ts.isCallExpression(type) ? unwrapExpression(type.expression) : type);
  if (!expression || !ts.isPropertyAccessExpression(expression)) return;
  const binding = resolveImportedBinding(expression.expression, checker);
  if (
    binding?.module &&
    sequelizePackages.includes(binding.module) &&
    (binding.exported === 'DataTypes' || binding.exported === 'DataType' || binding.exported === 'Sequelize')
  )
    return expression.name.text;
}

function isScalarAttribute(attribute: Expression | undefined, numeric: boolean, checker: CheckerAdapter): boolean {
  const kind = attributeKind(attribute, checker);
  return kind !== undefined && (numeric ? numericAttributes : scalarAttributes).has(kind);
}

function isVirtualAttribute(attribute: Expression | undefined, checker: CheckerAdapter): boolean {
  return attributeKind(attribute, checker) === 'VIRTUAL';
}

// A named schema can be configured next to its declaration or through an import from another file.
// Keep the previous conservative fallback when the loaded model's schema is unknown.
const schemaVirtuals = new WeakMap<ProgramAdapter, WeakMap<Node, ReadonlySet<string>>>();

function mongooseVirtuals(
  model: Expression,
  checker: CheckerAdapter,
  program: ProgramAdapter,
): ReadonlySet<string> | undefined {
  const declaration = initializerOf(model, checker);
  if (!declaration || !ts.isCallExpression(declaration)) return;
  const argument = unwrapExpression(declaration.arguments[1]);
  const schema = argument && (ts.isIdentifier(argument) ? initializerOf(argument, checker) : argument);
  if (!schema || (!ts.isObjectLiteralExpression(schema) && !ts.isNewExpression(schema))) return;
  const cached = schemaVirtuals.get(program) ?? new WeakMap<Node, ReadonlySet<string>>();
  schemaVirtuals.set(program, cached);
  const previous = cached.get(schema);
  if (previous) return previous;
  const virtuals = new Set<string>();
  const visit = (node: Node): void => {
    if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
      const { name, expression } = node.expression;
      const field = name.text === 'virtual' && stringValue(node.arguments[0]);
      if (field && initializerOf(expression, checker) === schema) virtuals.add(field);
    }
    ts.forEachChild(node, visit);
  };
  for (const file of program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? []) {
    if (!file.isDeclarationFile && /\.\s*virtual\b/.test(file.text)) visit(file);
  }
  cached.set(schema, virtuals);
  return virtuals;
}

export { isScalarAttribute, isVirtualAttribute, mongooseVirtuals, sequelizeAttributes, sequelizePackages };
