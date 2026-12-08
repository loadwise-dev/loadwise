import { ts } from '../engine/compiler.js';
import { typeFromPackage } from '../analysis/package-types.js';
import { declaredInPackage, decoratorsOf, initializerOf, stringValue } from '../schema/ts-helpers.js';
import {
  constInitializer,
  effectiveProperty,
  importedMember,
  isUnshadowedGlobal,
  resolveImportedBinding,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type { Expression, Node, ObjectLiteralExpression, SourceFile, SyntaxKind } from 'typescript';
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

function sequelizeConstructor(receiver: Expression, checker: CheckerAdapter) {
  const creation = ts.isNewExpression(receiver) ? receiver : initializerOf(receiver, checker);
  if (creation && ts.isNewExpression(creation) && declaredInPackage(creation.expression, checker, sequelizePackages))
    return creation;
}

function hasGlobalModelDefaults(receiver: Expression, checker: CheckerAdapter): boolean {
  const creation = sequelizeConstructor(receiver, checker);
  if (!creation) return false;
  const args = creation.arguments;
  // The older three-argument constructor takes database, username and password.
  if (!args?.length || args.length === 3) return false;
  const options = unwrapExpression(args.at(-1));
  if (!options || stringValue(options) !== undefined) return false;
  if (!ts.isObjectLiteralExpression(options)) return true;
  const defaults = effectiveProperty(options, 'define');
  if (!defaults) return false;
  if (defaults === 'unknown' || !ts.isPropertyAssignment(defaults)) return true;
  const value = unwrapExpression(defaults.initializer);
  return (
    !ts.isObjectLiteralExpression(value) ||
    ['defaultScope', 'hooks', 'paranoid', 'timestamps', 'validate', 'version'].some((key) =>
      effectiveProperty(value, key),
    )
  );
}

function hasOpaqueSequelizeValidation(attributes: ObjectLiteralExpression): boolean {
  return attributes.properties.some((property) => {
    if (!ts.isPropertyAssignment(property)) return false;
    const value = unwrapExpression(property.initializer);
    return ts.isObjectLiteralExpression(value) && Boolean(effectiveProperty(value, 'validate'));
  });
}

function sourcesWithSetup(roots: readonly SourceFile[], checker: CheckerAdapter): Set<SourceFile> {
  const sources = new Set(roots);
  for (const source of roots) {
    for (const statement of source.statements) {
      if (!ts.isImportDeclaration(statement) || statement.importClause) continue;
      const imported = checker.getSymbolAtLocation(statement.moduleSpecifier)?.declarations?.[0];
      if (imported && ts.isSourceFile(imported) && !imported.isDeclarationFile) sources.add(imported);
    }
  }
  return sources;
}

function sequelizeDefinition(model: Expression, checker: CheckerAdapter) {
  const declaration = initializerOf(model, checker);
  if (!declaration) return;
  if (!ts.isClassDeclaration(declaration)) {
    if (!ts.isCallExpression(declaration) || !ts.isPropertyAccessExpression(declaration.expression)) return;
    if (
      declaration.expression.name.text !== 'define' ||
      !declaredInPackage(declaration.expression, checker, sequelizePackages) ||
      hasGlobalModelDefaults(declaration.expression.expression, checker)
    )
      return;
    const attributes = unwrapExpression(declaration.arguments[1]);
    const options = unwrapExpression(declaration.arguments[2]);
    if (attributes && ts.isObjectLiteralExpression(attributes))
      return {
        attributes,
        options,
        knownOwner: Boolean(sequelizeConstructor(declaration.expression.expression, checker)),
      };
    return;
  }
  if (decoratorsOf(declaration).length) return;
  let definition:
    { attributes: ObjectLiteralExpression; options: Expression | undefined; knownOwner: boolean } | undefined;
  const sources = sourcesWithSetup([declaration.getSourceFile(), model.getSourceFile()], checker);
  for (const statement of [...sources].flatMap((source) => source.statements)) {
    if (!ts.isExpressionStatement(statement)) continue;
    const call = unwrapExpression(statement.expression);
    if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) continue;
    const { name, expression } = call.expression;
    if (name.text !== 'init' || initializerOf(expression, checker) !== declaration) continue;
    const attributes = unwrapExpression(call.arguments[0]);
    const options = unwrapExpression(call.arguments[1]);
    const owner =
      options && ts.isObjectLiteralExpression(options) ? effectiveProperty(options, 'sequelize') : undefined;
    const assigned =
      owner && owner !== 'unknown' && ts.isPropertyAssignment(owner) ? unwrapExpression(owner.initializer) : undefined;
    const shorthand =
      owner && owner !== 'unknown' && ts.isShorthandPropertyAssignment(owner)
        ? checker.getShorthandAssignmentValueSymbol(owner.name)?.valueDeclaration
        : undefined;
    const instance =
      assigned ??
      (shorthand && ts.isVariableDeclaration(shorthand) ? unwrapExpression(shorthand.initializer) : undefined);
    if (
      definition ||
      (instance && hasGlobalModelDefaults(instance, checker)) ||
      !declaredInPackage(call.expression, checker, sequelizePackages) ||
      !attributes ||
      !ts.isObjectLiteralExpression(attributes)
    )
      return;
    definition = {
      attributes,
      options,
      knownOwner: !owner || Boolean(instance && sequelizeConstructor(instance, checker)),
    };
  }
  return definition;
}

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

function attributeKind(attribute: Expression | undefined, checker: CheckerAdapter): string | undefined {
  const property =
    attribute && ts.isObjectLiteralExpression(attribute) ? effectiveProperty(attribute, 'type') : undefined;
  if (property && (property === 'unknown' || !ts.isPropertyAssignment(property))) return;
  const type = property ? unwrapExpression(property.initializer) : attribute;
  if (type) return sequelizeDataType(type, checker);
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

const prototypeOverrides = new WeakMap<ProgramAdapter, WeakMap<Node, boolean>>();

function mutatesModelPrototype(
  model: Expression,
  checker: CheckerAdapter,
  program: ProgramAdapter,
  packages: readonly string[],
): boolean {
  const definition = initializerOf(model, checker);
  if (!definition) return false;
  const cache = prototypeOverrides.get(program) ?? new WeakMap<Node, boolean>();
  prototypeOverrides.set(program, cache);
  const prior = cache.get(definition);
  if (prior !== undefined) return prior;
  const declarations = new Set<Node>([definition]);
  let declared = definition;
  while (ts.isClassDeclaration(declared)) {
    const parent = declared.heritageClauses?.find((clause) => clause.token === ts.SyntaxKind.ExtendsKeyword)?.types[0];
    const ancestor = parent && initializerOf(parent.expression, checker);
    if (!ancestor || declarations.has(ancestor)) break;
    declarations.add(ancestor);
    declared = ancestor;
  }
  const targetsPrototype = (owner: Expression): boolean => {
    const expression = unwrapExpression(owner);
    const prototype = (ts.isIdentifier(expression) && constInitializer(expression, checker)) || expression;
    if (
      (!ts.isPropertyAccessExpression(prototype) && !ts.isElementAccessExpression(prototype)) ||
      staticMemberName(prototype) !== 'prototype'
    )
      return false;
    const target = initializerOf(prototype.expression, checker);
    return Boolean(target && declarations.has(target)) || declaredInPackage(prototype.expression, checker, packages);
  };
  const overrides = (node: Node): true | undefined => {
    if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
      const member = unwrapExpression(node.left);
      if (
        (ts.isPropertyAccessExpression(member) || ts.isElementAccessExpression(member)) &&
        targetsPrototype(member.expression)
      )
        return true;
    }
    if (ts.isCallExpression(node) && node.arguments.length >= 2) {
      const callee = unwrapExpression(node.expression);
      if (
        (ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee)) &&
        targetsPrototype(node.arguments[0])
      ) {
        const method = staticMemberName(callee);
        const object = isUnshadowedGlobal(callee.expression, 'Object', checker);
        const reflect = isUnshadowedGlobal(callee.expression, 'Reflect', checker);
        if ((method === 'defineProperty' && (object || reflect)) || (method === 'set' && reflect)) return true;
        if (method === 'assign' && object) return true;
      }
    }
    return ts.forEachChild(node, overrides);
  };
  const sources = program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? [];
  const found = sources.some((file) => !file.isDeclarationFile && file.text.includes('prototype') && overrides(file));
  cache.set(definition, found);
  return found;
}

function mongoosePlugin(callee: Expression, checker: CheckerAdapter): boolean {
  if (ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee))
    return (
      staticMemberName(callee) === 'plugin' &&
      (resolveImportedBinding(callee.expression, checker)?.module === 'mongoose' ||
        typeFromPackage(checker.getTypeAtLocation(callee.expression), ['mongoose'], ['Connection', 'Mongoose']))
    );
  const binding = resolveImportedBinding(callee, checker);
  return binding?.module === 'mongoose' && binding.exported === 'plugin';
}

const globalPlugins = new WeakMap<ProgramAdapter, boolean>();
function hasGlobalMongoosePlugins(program: ProgramAdapter, checker: CheckerAdapter): boolean {
  const cached = globalPlugins.get(program);
  if (cached !== undefined) return cached;
  const register = (node: Node): true | undefined => {
    if (ts.isCallExpression(node)) {
      const callee = unwrapExpression(node.expression);
      if (mongoosePlugin(callee, checker)) return true;
      const alias = ts.isIdentifier(callee) ? constInitializer(callee, checker) : undefined;
      if (alias && mongoosePlugin(alias, checker)) return true;
      if (alias && ts.isCallExpression(alias)) {
        const bind = unwrapExpression(alias.expression);
        if (
          (ts.isPropertyAccessExpression(bind) || ts.isElementAccessExpression(bind)) &&
          staticMemberName(bind) === 'bind' &&
          mongoosePlugin(unwrapExpression(bind.expression), checker)
        )
          return true;
      }
    }
    return ts.forEachChild(node, register);
  };
  const sources = program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? [];
  const found = sources.some((file) => !file.isDeclarationFile && /\bplugin\b/.test(file.text) && register(file));
  globalPlugins.set(program, found);
  return found;
}

const mongooseValidators = [
  'enum',
  'match',
  'min',
  'max',
  'minlength',
  'maxlength',
  'minLength',
  'maxLength',
  'validate',
];

function hasDocumentValidation(fields: ObjectLiteralExpression): boolean {
  const findRequired = (node: Node): true | undefined => {
    if (
      node !== fields &&
      ts.isObjectLiteralExpression(node) &&
      (changesOption(node, 'required', ts.SyntaxKind.FalseKeyword) ||
        mongooseValidators.some((key) => effectiveProperty(node, key)))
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
  let timestampsEnabled = false;
  if (ts.isNewExpression(schema)) {
    const binding = resolveImportedBinding(schema.expression, checker);
    if (binding?.module !== 'mongoose' || binding.exported !== 'Schema') return;
    const options = unwrapExpression(schema.arguments?.[1]);
    if (
      changesOption(options, 'optimisticConcurrency', ts.SyntaxKind.FalseKeyword) ||
      changesOption(options, 'validateBeforeSave', ts.SyntaxKind.TrueKeyword) ||
      (options &&
        ts.isObjectLiteralExpression(options) &&
        ['shardKey', 'statics'].some((key) => effectiveProperty(options, key)))
    )
      return;
    timestampsEnabled = changesOption(options, 'timestamps', ts.SyntaxKind.FalseKeyword);
    const definition = unwrapExpression(schema.arguments?.[0]);
    if (!definition) return;
    fields = definition;
  }
  if (!ts.isObjectLiteralExpression(fields)) return;
  const cached = schemaVirtuals.get(program) ?? new WeakMap<Node, ReadonlySet<string> | false>();
  schemaVirtuals.set(program, cached);
  const previous = cached.get(schema);
  if (previous !== undefined) return previous ? { fields, virtuals: previous, timestampsEnabled } : undefined;
  if (hasDocumentValidation(fields)) {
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
    if (
      (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) &&
      ['options', 'methods', 'statics'].includes(staticMemberName(node) ?? '') &&
      isSchema(node.expression)
    )
      return true;
    if (ts.isCallExpression(node) && node !== declaration) {
      if (ts.isPropertyAccessExpression(node.expression) || ts.isElementAccessExpression(node.expression)) {
        const { expression } = node.expression;
        const name = staticMemberName(node.expression) ?? '';
        if (name === 'virtual' && isSchema(expression)) {
          const field = stringValue(node.arguments[0]);
          if (field === undefined) return true;
          virtuals.add(field);
        }
        if (
          ['plugin', 'add', 'remove', 'set', 'pre', 'post', 'loadClass', 'method', 'static'].includes(name) &&
          isSchema(expression)
        )
          return true;
        if (
          ['set', 'get', 'validate', 'required'].includes(name) &&
          ts.isCallExpression(expression) &&
          (ts.isPropertyAccessExpression(expression.expression) ||
            ts.isElementAccessExpression(expression.expression)) &&
          staticMemberName(expression.expression) === 'path' &&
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
      !/\b(?:schema|virtual|plugin|add|remove|set|pre|post|loadClass|options|methods?|statics?)\b/.test(file.text)
    )
      continue;
    if (opaqueSchemaUse(file)) {
      cached.set(schema, false);
      return;
    }
  }
  cached.set(schema, virtuals);
  return { fields, virtuals, timestampsEnabled };
}

export {
  changesOption,
  hasOpaqueSequelizeValidation,
  hasSinglePrimaryKey,
  isPlainMongooseAttribute,
  isScalarAttribute,
  mongooseDefinition,
  mutatesModelPrototype,
  sequelizeDefinition,
  sequelizePackages,
};
