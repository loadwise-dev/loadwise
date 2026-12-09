import { configurationArgumentHasOwner, configurationPropertyValue } from './instance-save-configuration.js';
import { constAliasRoot } from './instance-save-overrides.js';
import { ts } from '../engine/compiler.js';
import { typeFromPackage } from '../analysis/package-types.js';
import { declaredInPackage, decoratorsOf, initializerOf, resolvedSymbol, stringValue } from '../schema/ts-helpers.js';
import {
  constInitializer,
  effectiveProperty,
  isUnshadowedGlobal,
  resolveImportedBinding,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type {
  CallExpression,
  Expression,
  ImportDeclaration,
  Node,
  ObjectLiteralExpression,
  SourceFile,
  Statement,
  SyntaxKind,
} from 'typescript';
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

function environmentUrl(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(expression);
  if (ts.isBinaryExpression(value)) {
    const operator = value.operatorToken.kind;
    return (
      (operator === ts.SyntaxKind.QuestionQuestionToken || operator === ts.SyntaxKind.BarBarToken) &&
      stringValue(unwrapExpression(value.right)) !== undefined &&
      environmentUrl(value.left, checker)
    );
  }
  if (!ts.isPropertyAccessExpression(value) && !ts.isElementAccessExpression(value)) return false;
  const environment = unwrapExpression(value.expression);
  return (
    (ts.isPropertyAccessExpression(environment) || ts.isElementAccessExpression(environment)) &&
    staticMemberName(environment) === 'env' &&
    isUnshadowedGlobal(unwrapExpression(environment.expression), 'process', checker)
  );
}

function isGlobalDefaultsPath(target: Expression, creation: Node, checker: CheckerAdapter): boolean {
  const path: (string | undefined)[] = [];
  const visited = new Set<Expression>();
  let receiver = constAliasRoot(target, checker);
  while (receiver && (ts.isPropertyAccessExpression(receiver) || ts.isElementAccessExpression(receiver))) {
    if (visited.has(receiver)) return false;
    visited.add(receiver);
    path.unshift(staticMemberName(receiver));
    receiver = constAliasRoot(receiver.expression, checker);
  }
  if (path[0] !== 'options') return false;
  if (path.length > 1 && path[1] !== undefined && path[1] !== 'define' && path[1] !== 'hooks') return false;
  return receiver === creation || (!!receiver && initializerOf(receiver, checker) === creation);
}

function writesGlobalDefaults(creation: Node, initialization: CallExpression, checker: CheckerAdapter): boolean {
  const statement = ts.findAncestor(initialization, ts.isStatement);
  const block = statement?.parent;
  if (!statement || !block || (!ts.isBlock(block) && !ts.isSourceFile(block))) return false;
  const initializationSource = initialization.getSourceFile();
  const otherSources = [...sourcesWithSetup([initializationSource, creation.getSourceFile()], checker)].filter(
    (source) => source !== initializationSource,
  );
  const earlierStatements = block.statements.slice(0, block.statements.indexOf(statement));
  return [...earlierStatements, ...otherSources.flatMap((source) => source.statements)].some((earlier) => {
    if (writesSequelizeSetup(earlier, creation, checker)) return true;
    if (!ts.isExpressionStatement(earlier)) return false;
    const call = unwrapExpression(earlier.expression);
    if (!ts.isCallExpression(call) || !ts.isIdentifier(call.expression)) return false;
    const definition = resolvedSymbol(call.expression, checker)?.valueDeclaration;
    return (
      !!definition &&
      ts.isFunctionDeclaration(definition) &&
      definition.getSourceFile() === earlier.getSourceFile() &&
      definition.body?.statements.some((member) => writesSequelizeSetup(member, creation, checker)) === true
    );
  });
}

function writesSequelizeSetup(statement: Statement, creation: Node, checker: CheckerAdapter): boolean {
  if (!ts.isExpressionStatement(statement)) return false;
  const expression = unwrapExpression(statement.expression);
  if (ts.isCallExpression(expression)) {
    return (
      passesSequelizeOwner(expression, creation, checker) || reflectivelyWritesDefaults(expression, creation, checker)
    );
  }
  return (
    ts.isBinaryExpression(expression) &&
    expression.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    isGlobalDefaultsPath(expression.left, creation, checker)
  );
}

function passesSequelizeOwner(call: CallExpression, creation: Node, checker: CheckerAdapter): boolean {
  const receiver = unwrapExpression(call.expression);
  // The package initializer consumes { sequelize } as its expected connection option.
  if (
    receiver &&
    (ts.isPropertyAccessExpression(receiver) || ts.isElementAccessExpression(receiver)) &&
    staticMemberName(receiver) === 'init' &&
    declaredInPackage(receiver, checker, sequelizePackages)
  )
    return false;
  return call.arguments.some((argument) =>
    configurationArgumentHasOwner(
      argument,
      checker,
      (value) => value === creation || initializerOf(value, checker) === creation,
    ),
  );
}

function reflectivelyWritesDefaults(call: CallExpression, creation: Node, checker: CheckerAdapter): boolean {
  const target = call.arguments[0];
  if (!target || !isGlobalDefaultsPath(target, creation, checker)) return false;
  const method = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(method) && !ts.isElementAccessExpression(method)) return false;
  const name = staticMemberName(method) ?? '';
  return (
    (['assign', 'defineProperty', 'defineProperties'].includes(name) &&
      isUnshadowedGlobal(method.expression, 'Object', checker)) ||
    (['set', 'defineProperty'].includes(name) && isUnshadowedGlobal(method.expression, 'Reflect', checker))
  );
}
function hasOpaqueOrGlobalDefaults(
  receiver: Expression,
  initialization: CallExpression,
  checker: CheckerAdapter,
): boolean {
  const creation = sequelizeConstructor(receiver, checker);
  if (!creation || writesGlobalDefaults(creation, initialization, checker)) return true;
  const args = creation.arguments;
  // The older three-argument constructor takes database, username and password.
  if (!args?.length || args.length === 3) return false;
  const options = unwrapExpression(args.at(-1));
  if (!options || stringValue(options) !== undefined) return false;
  const type = checker.getTypeAtLocation(options);
  if (type.flags & ts.TypeFlags.StringLike || environmentUrl(options, checker)) return false;
  if (!ts.isObjectLiteralExpression(options)) return true;
  if (effectiveProperty(options, 'hooks')) return true;
  const defaults = effectiveProperty(options, 'define');
  if (!defaults) return false;
  if (defaults === 'unknown' || !ts.isPropertyAssignment(defaults)) return true;
  const value = unwrapExpression(defaults.initializer);
  return (
    !ts.isObjectLiteralExpression(value) ||
    ['defaultScope', 'getterMethods', 'hooks', 'paranoid', 'setterMethods', 'timestamps', 'validate', 'version'].some(
      (key) => effectiveProperty(value, key),
    )
  );
}

function spreadAttributes(expression: Expression, checker: CheckerAdapter) {
  const spread = localDefinition(expression, checker);
  return spread && ts.isObjectLiteralExpression(spread) ? spread : undefined;
}

function hasOpaqueSequelizeValidation(
  attributes: ObjectLiteralExpression,
  checker: CheckerAdapter,
  visited = new Set<Node>(),
): boolean {
  if (visited.has(attributes)) return true;
  visited.add(attributes);
  const found = attributes.properties.some((property) => {
    if (ts.isSpreadAssignment(property)) {
      const spread = spreadAttributes(property.expression, checker);
      return !spread || hasOpaqueSequelizeValidation(spread, checker, visited);
    }
    if (!ts.isPropertyAssignment(property)) return false;
    const value = unwrapExpression(property.initializer);
    return ts.isObjectLiteralExpression(value) && Boolean(effectiveProperty(value, 'validate'));
  });
  visited.delete(attributes);
  return found;
}

function evaluatedImport(statement: ImportDeclaration, checker: CheckerAdapter): boolean {
  const clause = statement.importClause;
  if (!clause) return true;
  if (clause.isTypeOnly) return false;
  const bindings = clause.namedBindings;
  const names = [
    clause.name,
    ...(bindings && ts.isNamedImports(bindings)
      ? bindings.elements.filter((element) => !element.isTypeOnly).map((element) => element.name)
      : [bindings?.name]),
  ].filter((name) => name !== undefined);
  const known = new Set(names.map((name) => resolvedSymbol(name, checker)));
  known.delete(undefined);
  const runtimeReference = (node: Node): true | undefined => {
    if (ts.isTypeNode(node) || ts.isImportDeclaration(node)) return;
    if (
      ts.isIdentifier(node) &&
      names.some((name) => name.text === node.text) &&
      known.has(resolvedSymbol(node, checker))
    )
      return true;
    return ts.forEachChild(node, runtimeReference);
  };
  return !!ts.forEachChild(statement.getSourceFile(), runtimeReference);
}

function sourcesWithSetup(roots: readonly SourceFile[], checker: CheckerAdapter): Set<SourceFile> {
  const sources = new Set(roots);
  for (const source of sources) {
    for (const statement of source.statements) {
      if (!ts.isImportDeclaration(statement)) continue;
      const imported = checker.getSymbolAtLocation(statement.moduleSpecifier)?.declarations?.[0];
      if (
        imported &&
        ts.isSourceFile(imported) &&
        !imported.isDeclarationFile &&
        !sources.has(imported) &&
        evaluatedImport(statement, checker)
      )
        sources.add(imported);
    }
  }
  return sources;
}

function localDefinition(argument: Expression | undefined, checker: CheckerAdapter): Expression | undefined {
  const value = unwrapExpression(argument);
  if (!value || !ts.isIdentifier(value)) return value;
  const symbol = resolvedSymbol(value, checker);
  const declaration = symbol?.valueDeclaration;
  const initializer = constInitializer(value, checker);
  if (
    !initializer ||
    !ts.isObjectLiteralExpression(initializer) ||
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    declaration.getSourceFile() !== value.getSourceFile() ||
    declaration.pos >= value.pos
  )
    return;
  const statement = declaration.parent.parent;
  if (
    !ts.isVariableStatement(statement) ||
    ts.getModifiers(statement)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)
  )
    return;
  const otherReference = (node: Node): true | undefined => {
    if (
      node !== value &&
      node !== declaration.name &&
      ts.isIdentifier(node) &&
      node.text === value.text &&
      resolvedSymbol(node, checker) === symbol
    )
      return true;
    return ts.forEachChild(node, otherReference);
  };
  if (!otherReference(value.getSourceFile())) return initializer;
}

function sequelizeDefinition(model: Expression, checker: CheckerAdapter) {
  const declaration = initializerOf(model, checker);
  if (!declaration) return;
  if (!ts.isClassDeclaration(declaration)) {
    if (!ts.isCallExpression(declaration) || !ts.isPropertyAccessExpression(declaration.expression)) return;
    if (
      declaration.expression.name.text !== 'define' ||
      !declaredInPackage(declaration.expression, checker, sequelizePackages) ||
      hasOpaqueOrGlobalDefaults(declaration.expression.expression, declaration, checker)
    )
      return;
    const attributes = localDefinition(declaration.arguments[1], checker);
    const options = unwrapExpression(declaration.arguments[2]);
    if (attributes && ts.isObjectLiteralExpression(attributes)) return { attributes, options };
    return;
  }
  if (decoratorsOf(declaration).length) return;
  let definition: { attributes: ObjectLiteralExpression; options: Expression | undefined } | undefined;
  const sources = sourcesWithSetup([declaration.getSourceFile(), model.getSourceFile()], checker);
  for (const statement of [...sources].flatMap((source) => source.statements)) {
    if (!ts.isExpressionStatement(statement)) continue;
    const call = unwrapExpression(statement.expression);
    if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) continue;
    const { name, expression } = call.expression;
    if (name.text !== 'init' || initializerOf(expression, checker) !== declaration) continue;
    const attributes = localDefinition(call.arguments[0], checker);
    const options = unwrapExpression(call.arguments[1]);
    const owner =
      options && ts.isObjectLiteralExpression(options) ? effectiveProperty(options, 'sequelize') : undefined;
    const instance = configurationPropertyValue(owner, checker);
    if (
      definition ||
      (owner && (!instance || hasOpaqueOrGlobalDefaults(instance, call, checker))) ||
      !declaredInPackage(call.expression, checker, sequelizePackages) ||
      !attributes ||
      !ts.isObjectLiteralExpression(attributes)
    )
      return;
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
      const invocation = unwrapExpression(node.expression);
      const method =
        ts.isPropertyAccessExpression(invocation) || ts.isElementAccessExpression(invocation)
          ? staticMemberName(invocation)
          : undefined;
      const callee =
        (method === 'call' || method === 'apply') &&
        (ts.isPropertyAccessExpression(invocation) || ts.isElementAccessExpression(invocation))
          ? unwrapExpression(invocation.expression)
          : invocation;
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

function hasDocumentValidation(fields: ObjectLiteralExpression, checker: CheckerAdapter): boolean {
  const visited = new Set<Node>();
  const findRequired = (node: Node): true | undefined => {
    if (ts.isSpreadAssignment(node)) {
      const spread = spreadAttributes(node.expression, checker);
      if (!spread || visited.has(spread)) return true;
      visited.add(spread);
      const found = ts.forEachChild(spread, findRequired);
      visited.delete(spread);
      return found;
    }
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

const modelVirtuals = new WeakMap<ProgramAdapter, WeakMap<Node, ReadonlySet<string> | false>>();

function mongooseFields(schema: Node, checker: CheckerAdapter) {
  let fields = schema;
  let timestampsEnabled = false;
  if (ts.isNewExpression(schema)) {
    const binding = resolveImportedBinding(schema.expression, checker);
    const constructor = schema.expression;
    const importedSchema = binding?.module === 'mongoose' && binding.exported === 'Schema';
    const memberSchema =
      (ts.isPropertyAccessExpression(constructor) || ts.isElementAccessExpression(constructor)) &&
      staticMemberName(constructor) === 'Schema' &&
      declaredInPackage(constructor, checker, ['mongoose']);
    if (!importedSchema && !memberSchema) return;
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
    const definition = localDefinition(schema.arguments?.[0], checker);
    if (!definition) return;
    fields = definition;
  }
  if (!ts.isObjectLiteralExpression(fields)) return;
  return { fields, timestampsEnabled };
}

function changesModelSchema(
  call: CallExpression,
  {
    isModel,
    isSchema,
    virtuals,
  }: {
    isModel: (expression: Expression) => boolean;
    isSchema: (expression: Expression) => boolean;
    virtuals: Set<string>;
  },
): true | undefined {
  if (ts.isPropertyAccessExpression(call.expression) || ts.isElementAccessExpression(call.expression)) {
    const { expression } = call.expression;
    const name = staticMemberName(call.expression) ?? '';
    if (name === 'discriminator' && isModel(expression)) return true;
    if (name === 'virtual' && isSchema(expression)) {
      const field = stringValue(call.arguments[0]);
      if (field === undefined) return true;
      virtuals.add(field);
    }
    if (
      ['plugin', 'add', 'remove', 'set', 'pre', 'post', 'loadClass', 'method', 'static', 'path'].includes(name) &&
      isSchema(expression)
    )
      return true;
    if (
      ['set', 'get', 'validate', 'required'].includes(name) &&
      ts.isCallExpression(expression) &&
      (ts.isPropertyAccessExpression(expression.expression) || ts.isElementAccessExpression(expression.expression)) &&
      staticMemberName(expression.expression) === 'path' &&
      isSchema(expression.expression.expression)
    )
      return true;
  }
}

function mongooseDefinition(model: Expression, checker: CheckerAdapter, program: ProgramAdapter) {
  const declaration = initializerOf(model, checker);
  if (
    !declaration ||
    !ts.isCallExpression(declaration) ||
    !declaredInPackage(declaration.expression, checker, ['mongoose']) ||
    hasGlobalMongoosePlugins(program, checker)
  )
    return;
  const argument = unwrapExpression(declaration.arguments[1]);
  const schema = argument && (ts.isIdentifier(argument) ? initializerOf(argument, checker) : argument);
  if (!schema) return;
  const definition = mongooseFields(schema, checker);
  if (!definition) return;
  const { fields, timestampsEnabled } = definition;
  const cached = modelVirtuals.get(program) ?? new WeakMap<Node, ReadonlySet<string> | false>();
  modelVirtuals.set(program, cached);
  const previous = cached.get(declaration);
  if (previous !== undefined) return previous ? { fields, virtuals: previous, timestampsEnabled } : undefined;
  if (hasDocumentValidation(fields, checker)) {
    cached.set(declaration, false);
    return;
  }
  const virtuals = new Set<string>();
  const schemaName = argument && ts.isIdentifier(argument) ? argument.text : undefined;
  const modelName = ts.isIdentifier(model) ? model.text : undefined;
  const isModel = (expression: Expression) => initializerOf(expression, checker) === declaration;
  const isSchema = (expression: Expression) =>
    expression === schema ||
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
      if (changesModelSchema(node, { isModel, isSchema, virtuals })) return true;
      const isOwner = (value: Expression) => isSchema(value) || (ts.isIdentifier(value) && isModel(value));
      if (node.arguments.some((value) => configurationArgumentHasOwner(value, checker, isOwner))) return true;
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
      cached.set(declaration, false);
      return;
    }
  }
  cached.set(declaration, virtuals);
  return { fields, virtuals, timestampsEnabled };
}

export {
  changesOption,
  hasOpaqueSequelizeValidation,
  hasSinglePrimaryKey,
  isPlainMongooseAttribute,
  isScalarAttribute,
  mongooseDefinition,
  sequelizeDefinition,
  sequelizePackages,
};
