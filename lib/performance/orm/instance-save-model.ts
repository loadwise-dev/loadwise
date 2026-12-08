import { ts } from '../engine/compiler.js';
import { typeFromPackage } from '../analysis/package-types.js';
import { declaredInPackage, decoratorsOf, initializerOf, stringValue } from '../schema/ts-helpers.js';
import {
  effectiveProperty,
  isUnshadowedGlobal,
  resolveImportedBinding,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type { Expression, Node, ObjectLiteralExpression, SyntaxKind } from 'typescript';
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

function changesOption(options: Expression | undefined, key: string, expected: SyntaxKind): boolean {
  if (!options) return false;
  if (!ts.isObjectLiteralExpression(options)) return true;
  const property = effectiveProperty(options, key);
  if (!property) return false;
  return (
    property === 'unknown' ||
    !ts.isPropertyAssignment(property) ||
    unwrapExpression(property.initializer)?.kind !== expected
  );
}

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

const mongooseScalarTypes = new Set(['String', 'Number', 'Boolean', 'Date']);
function isPlainMongooseAttribute(attribute: Expression | undefined, checker: CheckerAdapter): boolean {
  const type = attribute && ts.isObjectLiteralExpression(attribute) ? effectiveProperty(attribute, 'type') : undefined;
  if (type && (type === 'unknown' || !ts.isPropertyAssignment(type))) return false;
  const value = type ? unwrapExpression(type.initializer) : attribute;
  return Boolean(
    value &&
    ts.isIdentifier(value) &&
    mongooseScalarTypes.has(value.text) &&
    isUnshadowedGlobal(value, value.text, checker),
  );
}

function hasSinglePrimaryKey(attributes: ObjectLiteralExpression, checker: CheckerAdapter): boolean {
  let primaryKeys = 0;
  for (const property of attributes.properties) {
    if (!ts.isPropertyAssignment(property)) return false;
    const attribute = unwrapExpression(property.initializer);
    if (!attribute) return false;
    if (!ts.isObjectLiteralExpression(attribute)) {
      if (!attributeKind(attribute, checker)) return false;
      continue;
    }
    const primaryKey = effectiveProperty(attribute, 'primaryKey');
    if (!primaryKey) continue;
    if (primaryKey === 'unknown' || !ts.isPropertyAssignment(primaryKey)) return false;
    const kind = unwrapExpression(primaryKey.initializer)?.kind;
    if (kind === ts.SyntaxKind.FalseKeyword) continue;
    if (kind !== ts.SyntaxKind.TrueKeyword || ++primaryKeys > 1) return false;
  }
  return primaryKeys === 1;
}

const globalPlugins = new WeakMap<ProgramAdapter, boolean>();
function hasGlobalMongoosePlugins(program: ProgramAdapter, checker: CheckerAdapter): boolean {
  const cached = globalPlugins.get(program);
  if (cached !== undefined) return cached;
  const register = (node: Node): true | undefined => {
    if (ts.isCallExpression(node)) {
      const callee = unwrapExpression(node.expression);
      if (ts.isPropertyAccessExpression(callee)) {
        if (
          callee.name.text === 'plugin' &&
          (resolveImportedBinding(callee.expression, checker)?.module === 'mongoose' ||
            typeFromPackage(checker.getTypeAtLocation(callee.expression), ['mongoose'], ['Connection', 'Mongoose']))
        )
          return true;
      } else {
        const binding = resolveImportedBinding(callee, checker);
        if (binding?.module === 'mongoose' && binding.exported === 'plugin') return true;
      }
    }
    return ts.forEachChild(node, register);
  };
  const sources = program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? [];
  const found = sources.some((file) => !file.isDeclarationFile && /\bplugin\b/.test(file.text) && register(file));
  globalPlugins.set(program, found);
  return found;
}

function hasRequiredPath(fields: ObjectLiteralExpression): boolean {
  const findRequired = (node: Node): true | undefined => {
    if (
      node !== fields &&
      ts.isObjectLiteralExpression(node) &&
      changesOption(node, 'required', ts.SyntaxKind.FalseKeyword)
    )
      return true;
    return ts.forEachChild(node, findRequired);
  };
  return Boolean(findRequired(fields));
}

const schemaVirtuals = new WeakMap<ProgramAdapter, WeakMap<Node, ReadonlySet<string> | false>>();

function mongooseDefinition(model: Expression, checker: CheckerAdapter, program: ProgramAdapter) {
  const declaration = initializerOf(model, checker);
  if (!declaration || !ts.isCallExpression(declaration) || hasGlobalMongoosePlugins(program, checker)) return;
  const argument = unwrapExpression(declaration.arguments[1]);
  const schema = argument && (ts.isIdentifier(argument) ? initializerOf(argument, checker) : argument);
  if (!schema) return;
  let fields = schema;
  if (ts.isNewExpression(schema)) {
    const binding = resolveImportedBinding(schema.expression, checker);
    if (binding?.module !== 'mongoose' || binding.exported !== 'Schema') return;
    const options = unwrapExpression(schema.arguments?.[1]);
    if (
      changesOption(options, 'optimisticConcurrency', ts.SyntaxKind.FalseKeyword) ||
      changesOption(options, 'validateBeforeSave', ts.SyntaxKind.TrueKeyword)
    )
      return;
    const definition = unwrapExpression(schema.arguments?.[0]);
    if (!definition) return;
    fields = definition;
  }
  if (!ts.isObjectLiteralExpression(fields)) return;
  const cached = schemaVirtuals.get(program) ?? new WeakMap<Node, ReadonlySet<string> | false>();
  schemaVirtuals.set(program, cached);
  const previous = cached.get(schema);
  if (previous !== undefined) return previous ? { fields, virtuals: previous } : undefined;
  if (hasRequiredPath(fields)) {
    cached.set(schema, false);
    return;
  }
  const virtuals = new Set<string>();
  const schemaName = argument && ts.isIdentifier(argument) ? argument.text : undefined;
  const modelName = ts.isIdentifier(model) ? model.text : undefined;
  const isModel = (expression: Expression) => initializerOf(expression, checker) === declaration;
  const isSchema = (expression: Expression) =>
    initializerOf(expression, checker) === schema ||
    (ts.isPropertyAccessExpression(expression) && expression.name.text === 'schema' && isModel(expression.expression));
  // A plugin or helper can register paths the literal schema does not describe.
  const opaqueSchemaUse = (node: Node): true | undefined => {
    if (ts.isPropertyAccessExpression(node) && node.name.text === 'options' && isSchema(node.expression)) return true;
    if (ts.isCallExpression(node) && node !== declaration) {
      if (ts.isPropertyAccessExpression(node.expression)) {
        const { name, expression } = node.expression;
        if (name.text === 'virtual' && isSchema(expression)) {
          const field = stringValue(node.arguments[0]);
          if (field === undefined) return true;
          virtuals.add(field);
        }
        if (['plugin', 'add', 'remove', 'set', 'pre', 'post', 'loadClass'].includes(name.text) && isSchema(expression))
          return true;
        if (
          ['set', 'get', 'validate', 'required'].includes(name.text) &&
          ts.isCallExpression(expression) &&
          ts.isPropertyAccessExpression(expression.expression) &&
          expression.expression.name.text === 'path' &&
          isSchema(expression.expression.expression)
        )
          return true;
      }
      if (node.arguments.some((value) => isSchema(value) || (ts.isIdentifier(value) && isModel(value)))) return true;
    }
    return ts.forEachChild(node, opaqueSchemaUse);
  };
  for (const file of program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? []) {
    if (file.isDeclarationFile) continue;
    const refersToSchema =
      (schemaName && file.text.includes(schemaName)) || (modelName && file.text.includes(modelName));
    if (
      !refersToSchema &&
      !/\.\s*(?:schema|virtual|plugin|add|remove|set|pre|post|loadClass|options)\b/.test(file.text)
    )
      continue;
    if (opaqueSchemaUse(file)) {
      cached.set(schema, false);
      return;
    }
  }
  cached.set(schema, virtuals);
  return { fields, virtuals };
}

export {
  changesOption,
  hasSinglePrimaryKey,
  isPlainMongooseAttribute,
  isScalarAttribute,
  mongooseDefinition,
  sequelizeDefinition,
  sequelizePackages,
};
