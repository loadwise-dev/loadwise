import { ts } from '../engine/compiler.js';
import { declaredInPackage, decoratorsOf, initializerOf, stringValue } from '../schema/ts-helpers.js';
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

function sequelizeDefinition(model: Expression, checker: CheckerAdapter) {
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
    const options = unwrapExpression(declaration.arguments[2]);
    if (attributes && ts.isObjectLiteralExpression(attributes)) return { attributes, options };
    return;
  }
  if (decoratorsOf(declaration).length) return;
  let definition: { attributes: ObjectLiteralExpression; options: Expression | undefined } | undefined;
  for (const statement of declaration.getSourceFile().statements) {
    if (!ts.isExpressionStatement(statement)) continue;
    const call = unwrapExpression(statement.expression);
    if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) continue;
    const { name, expression } = call.expression;
    if (name.text !== 'init' || initializerOf(expression, checker) !== declaration) continue;
    const attributes = unwrapExpression(call.arguments[0]);
    const options = unwrapExpression(call.arguments[1]);
    if (definition || !attributes || !ts.isObjectLiteralExpression(attributes)) return;
    definition = { attributes, options };
  }
  return definition;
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

const schemaVirtuals = new WeakMap<ProgramAdapter, WeakMap<Node, ReadonlySet<string> | false>>();

function mongooseDefinition(model: Expression, checker: CheckerAdapter, program: ProgramAdapter) {
  const declaration = initializerOf(model, checker);
  if (!declaration || !ts.isCallExpression(declaration)) return;
  const argument = unwrapExpression(declaration.arguments[1]);
  const schema = argument && (ts.isIdentifier(argument) ? initializerOf(argument, checker) : argument);
  if (!schema) return;
  let fields = schema;
  if (ts.isNewExpression(schema)) {
    const binding = resolveImportedBinding(schema.expression, checker);
    if (binding?.module !== 'mongoose' || binding.exported !== 'Schema') return;
    const definition = unwrapExpression(schema.arguments?.[0]);
    if (!definition) return;
    fields = definition;
  }
  if (!ts.isObjectLiteralExpression(fields)) return;
  const cached = schemaVirtuals.get(program) ?? new WeakMap<Node, ReadonlySet<string> | false>();
  schemaVirtuals.set(program, cached);
  const previous = cached.get(schema);
  if (previous !== undefined) return previous ? { fields, virtuals: previous } : undefined;
  const virtuals = new Set<string>();
  const schemaName = argument && ts.isIdentifier(argument) ? argument.text : undefined;
  const isSchema = (expression: Expression) => initializerOf(expression, checker) === schema;
  // A plugin or helper can register paths the literal schema does not describe.
  const opaqueSchemaUse = (node: Node): true | undefined => {
    if (ts.isCallExpression(node) && node !== declaration) {
      if (ts.isPropertyAccessExpression(node.expression)) {
        const { name, expression } = node.expression;
        if (name.text === 'virtual' && isSchema(expression)) {
          const field = stringValue(node.arguments[0]);
          if (field === undefined) return true;
          virtuals.add(field);
        }
        if (['plugin', 'add', 'remove'].includes(name.text) && isSchema(expression)) return true;
      }
      if (node.arguments.some((value) => ts.isIdentifier(value) && isSchema(value))) return true;
    }
    return ts.forEachChild(node, opaqueSchemaUse);
  };
  if (schemaName) {
    for (const file of program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? []) {
      if (
        file.isDeclarationFile ||
        (!file.text.includes(schemaName) && !/\.\s*(?:virtual|plugin|add|remove)\b/.test(file.text))
      )
        continue;
      if (opaqueSchemaUse(file)) {
        cached.set(schema, false);
        return;
      }
    }
  }
  cached.set(schema, virtuals);
  return { fields, virtuals };
}

export { isScalarAttribute, mongooseDefinition, sequelizeDefinition, sequelizePackages };
