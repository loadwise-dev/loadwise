// sequelize-missing-raw: a Sequelize read whose model instances are only returned or serialized,
// where `raw: true` would skip building them. Modeled on mongoose-missing-lean.
import { ts } from '../../shared/analysis/compiler.js';
import { declaredInPackage, symbolDeclarations } from '../schema/ts-helpers.js';
import {
  constInitializer,
  effectiveProperty,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { bindingUses, mayWriteLimit } from './http-options-writes.js';
import { queueReferencedDeclarations } from './read-result-uses.js';
import { readReachesOutput, shorthandUses } from './sequelize-raw-output.js';
import type {
  CallExpression,
  ClassDeclaration,
  Expression,
  Node,
  ObjectLiteralExpression,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const RULE_ID = 'sequelize-missing-raw';
const SEQUELIZE_PACKAGES = ['sequelize', 'sequelize-typescript', '@sequelize/core'];
// The index of the options argument for each read method.
const READ_OPTIONS_INDEX = new Map([
  ['findAll', 0],
  ['findOne', 0],
  ['findAndCountAll', 0],
  ['findByPk', 1],
]);
// Any `raw` or `plain` value is a deliberate choice, and raw would flatten `include` rows into dotted
// keys, so a read that sets any of these is left alone.
const SHAPE_OPTIONS = ['raw', 'plain', 'include'];
const MAX_OPTIONS_DEPTH = 8;
// Getters, virtual attributes and a custom toJSON exist only on model instances, and a default scope
// can add includes that raw rows would flatten, so raw rows would change the output.
const INSTANCE_OUTPUT_NAMES = new Set(['VIRTUAL', 'toJSON', 'getterMethods', 'defaultScope', 'DefaultScope']);
const GETTER_OPTION = 'get';
const MODEL_BASE = 'Model';
const SEQUELIZE_TYPESCRIPT = 'sequelize-typescript';
const TABLE_DECORATOR = 'Table';
const DEFAULT_IMPORT = 'default';
const NAMESPACE_IMPORT = '*';
const REQUIRE = 'require';
const INIT_METHOD = 'init';
const DEFINE_METHOD = 'define';
// `define(modelName, attributes, options)`: the definition starts at the attributes.
const DEFINE_ATTRIBUTES_INDEX = 1;

// True only when the options are known and name none of raw, plain or include. Spreads of unknown
// objects, non-literal options and mutated option objects are unknown.
function lacksShapeOptions(expression: Expression | undefined, checker: CheckerAdapter, depth = 0): boolean {
  if (!expression) return true;
  if (depth >= MAX_OPTIONS_DEPTH) return false;
  let options = unwrapExpression(expression);
  if (ts.isIdentifier(options)) {
    const literal = constInitializer(options, checker);
    if (
      !literal ||
      !ts.isObjectLiteralExpression(literal) ||
      mayWriteLimit(literal, options, SHAPE_OPTIONS, SHAPE_OPTIONS, checker)
    ) {
      return false;
    }
    options = literal;
  }
  if (!ts.isObjectLiteralExpression(options)) return false;
  return options.properties.every((property) => {
    if (ts.isSpreadAssignment(property)) return lacksShapeOptions(property.expression, checker, depth + 1);
    const name = staticPropertyName(property.name);
    return name !== undefined && !SHAPE_OPTIONS.includes(name);
  });
}

function isGetterDefinition(node: Node): boolean {
  if (ts.isGetAccessorDeclaration(node)) return ts.isClassLike(node.parent);
  // `attribute.get = getter` or `attribute['get'] = getter` adds a getter to an attribute definition
  // after it is declared.
  if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) {
    const assignment = node.parent;
    return (
      staticMemberName(node) === GETTER_OPTION &&
      ts.isBinaryExpression(assignment) &&
      assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      assignment.left === node
    );
  }
  if (!ts.isMethodDeclaration(node) && !ts.isPropertyAssignment(node) && !ts.isShorthandPropertyAssignment(node)) {
    return false;
  }
  return ts.isObjectLiteralExpression(node.parent) && staticPropertyName(node.name) === GETTER_OPTION;
}

// One walk per file per run: every read in a file, and every read of a model, checks the same files.
const customizationsByFile = new WeakMap<SourceFile, Node[]>();

// `toJSON() {}`, `DataTypes.VIRTUAL`, their quoted forms such as `{ 'toJSON': ... }`, and getters.
function outputCustomizations(sourceFile: SourceFile): Node[] {
  const known = customizationsByFile.get(sourceFile);
  if (known) return known;
  const found: Node[] = [];
  (function visit(node: Node): void {
    if ((ts.isIdentifier(node) || ts.isStringLiteral(node)) && INSTANCE_OUTPUT_NAMES.has(node.text)) found.push(node);
    else if (isGetterDefinition(node)) found.push(node);
    ts.forEachChild(node, visit);
  })(sourceFile);
  customizationsByFile.set(sourceFile, found);
  return found;
}

// The class an `Other.init(...)` call defines, or undefined for any other call.
function initializedClass(call: CallExpression, checker: CheckerAdapter): Node | undefined {
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== INIT_METHOD) return;
  const declarations = symbolDeclarations(callee.expression, checker);
  return declarations.length === 1 && ts.isClassDeclaration(declarations[0]) ? declarations[0] : undefined;
}

// The variable a `sequelize.define(...)` call initializes, or undefined for any other call.
function definedVariable(call: CallExpression): Node | undefined {
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== DEFINE_METHOD) return;
  let value: Node = call;
  while (isExpressionWrapper(value.parent)) value = value.parent;
  const declaration = value.parent;
  return ts.isVariableDeclaration(declaration) && declaration.initializer === value ? declaration : undefined;
}

function isLocalConstant(declaration: VariableDeclaration): boolean {
  const statement = declaration.parent.parent;
  if (!(declaration.parent.flags & ts.NodeFlags.Const) || !ts.isVariableStatement(statement)) return false;
  if (!ts.isIdentifier(declaration.name)) return false;
  if (ts.getModifiers(statement)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)) return false;
  const scope = statement.parent;
  if (!ts.isSourceFile(scope)) return true;
  const name = declaration.name.text;
  return (
    ts.isExternalModule(scope) &&
    !scope.statements.some(
      (entry) =>
        ts.isExportDeclaration(entry) &&
        !entry.moduleSpecifier &&
        entry.exportClause &&
        ts.isNamedExports(entry.exportClause) &&
        entry.exportClause.elements.some((specifier) => (specifier.propertyName ?? specifier.name).text === name),
    )
  );
}

// A local const used only as a model-definition argument gives the customization one owner.
function usedByOtherModel(declaration: VariableDeclaration, model: Node, checker: CheckerAdapter): boolean {
  if (!isLocalConstant(declaration)) return false;
  const references = [
    ...bindingUses(declaration, checker),
    ...shorthandUses(declaration, checker).map(({ name }) => name),
  ];
  if (references.length !== 1) return false;
  let argument: Node = references[0];
  for (;;) {
    const parent = argument.parent;
    if (isExpressionWrapper(parent)) {
      argument = parent;
    } else if (
      ts.isObjectLiteralExpression(parent.parent) &&
      ((ts.isPropertyAssignment(parent) && parent.initializer === argument) ||
        (ts.isSpreadAssignment(parent) && parent.expression === argument) ||
        (ts.isShorthandPropertyAssignment(parent) && parent.name === argument))
    ) {
      argument = parent.parent;
    } else {
      break;
    }
  }
  const call = argument.parent;
  if (!ts.isCallExpression(call) || !call.arguments.some((value) => value === argument)) return false;
  const owner = initializedClass(call, checker);
  if (owner && ts.isClassDeclaration(owner)) {
    return (
      owner !== model &&
      extendsSequelizeModel(owner, checker) &&
      !owner.members.some(
        (member) =>
          member.name &&
          staticPropertyName(member.name) === INIT_METHOD &&
          ts.canHaveModifiers(member) &&
          ts.getModifiers(member)?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword),
      )
    );
  }
  const defined = definedVariable(call);
  return (
    !!defined && defined !== model && declaredInPackage(unwrapExpression(call.expression), checker, SEQUELIZE_PACKAGES)
  );
}

// A customization that belongs to another model leaves the queried one alone: a member of another class,
// or part of another model's `init` or `define` arguments. Code inside a function body could patch any
// model, so it always counts.
function belongsToOtherModel(customization: Node, model: Node, checker: CheckerAdapter): boolean {
  let child = customization;
  for (let parent = child.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isFunctionLike(parent) && 'body' in parent && parent.body === child) return false;
    if (ts.isClassLike(parent)) return parent !== model;
    if (ts.isVariableDeclaration(parent) && parent.initializer === child)
      return usedByOtherModel(parent, model, checker);
    if (ts.isCallExpression(parent) && parent.arguments.some((argument) => argument === child)) {
      const owner = initializedClass(parent, checker) ?? definedVariable(parent);
      if (owner) return owner !== model;
    }
  }
  return false;
}

function customizesInstanceOutput(sourceFile: SourceFile, model: Node, checker: CheckerAdapter): boolean {
  return outputCustomizations(sourceFile).some((node) => !belongsToOtherModel(node, model, checker));
}

// The object literal an attributes or options argument names, or undefined when it is built in a
// way the rule cannot read (a parameter, a call, a spread).
function inspectableObject(expression: Expression, checker: CheckerAdapter): ObjectLiteralExpression | undefined {
  let value = unwrapExpression(expression);
  if (ts.isIdentifier(value)) value = constInitializer(value, checker) ?? value;
  if (!ts.isObjectLiteralExpression(value) || value.properties.some(ts.isSpreadAssignment)) return;
  return value;
}

// An attribute definition the scan can read: a Sequelize data type (`DataTypes.STRING(50)`), an object
// literal without spreads, a literal, a conditional between readable values, or a const holding one of
// those. A parameter, another binding, a member of a project object or a call to a project helper could
// carry a getter the scan cannot see.
function isReadableAttributeValue(expression: Expression, checker: CheckerAdapter, depth = 0): boolean {
  const value = unwrapExpression(expression);
  if (ts.isObjectLiteralExpression(value)) return !value.properties.some(ts.isSpreadAssignment);
  if (ts.isCallExpression(value) || ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value)) {
    return isSequelizeRooted(value, checker);
  }
  if (ts.isConditionalExpression(value)) {
    return (
      depth < MAX_OPTIONS_DEPTH &&
      isReadableAttributeValue(value.whenTrue, checker, depth + 1) &&
      isReadableAttributeValue(value.whenFalse, checker, depth + 1)
    );
  }
  if (!ts.isIdentifier(value)) return ts.isLiteralExpression(value);
  const declarations = symbolDeclarations(value, checker);
  const [declaration] = declarations;
  return (
    depth < MAX_OPTIONS_DEPTH &&
    declarations.length === 1 &&
    ts.isVariableDeclaration(declaration) &&
    declaration.initializer !== undefined &&
    (declaration.parent.flags & ts.NodeFlags.Const) !== 0 &&
    isReadableAttributeValue(declaration.initializer, checker, depth + 1)
  );
}

// `DataTypes.STRING` or `Sequelize.DataTypes.STRING`: the chain starts at a Sequelize import.
function isSequelizeRooted(expression: Expression, checker: CheckerAdapter): boolean {
  let root = unwrapExpression(expression);
  while (ts.isPropertyAccessExpression(root) || ts.isElementAccessExpression(root) || ts.isCallExpression(root)) {
    root = unwrapExpression(root.expression);
  }
  const imported = importedBinding(root, checker);
  return imported !== undefined && SEQUELIZE_PACKAGES.includes(imported.module);
}

function hasReadableAttributes(attributes: ObjectLiteralExpression, checker: CheckerAdapter): boolean {
  return attributes.properties.every((property) => {
    if (ts.isShorthandPropertyAssignment(property)) return isReadableAttributeValue(property.name, checker);
    return !ts.isPropertyAssignment(property) || isReadableAttributeValue(property.initializer, checker);
  });
}

function hasInspectableArguments(call: CallExpression, firstIndex: number, checker: CheckerAdapter): boolean {
  const definitionArguments = call.arguments.slice(firstIndex);
  const attributes = definitionArguments[0] && inspectableObject(definitionArguments[0], checker);
  return (
    attributes !== undefined &&
    hasReadableAttributes(attributes, checker) &&
    definitionArguments.every((argument) => inspectableObject(argument, checker) !== undefined)
  );
}

// The `x` in `require('x')`.
function requiredModule(expression: Expression | undefined): string | undefined {
  const value = expression && unwrapExpression(expression);
  if (!value || !ts.isCallExpression(value) || value.arguments.length !== 1) return;
  if (!ts.isIdentifier(value.expression) || value.expression.text !== REQUIRE) return;
  const [specifier] = value.arguments;
  return ts.isStringLiteral(specifier) ? specifier.text : undefined;
}

// The package an identifier is imported or required from and the name it takes there (`default` and
// `*` for default and namespace imports), including `const { Model } = require('sequelize')`.
function importedBinding(
  identifier: Expression,
  checker: CheckerAdapter,
): { module: string; name: string } | undefined {
  if (!ts.isIdentifier(identifier)) return;
  const declaration = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
  if (!declaration) return;
  if (ts.isBindingElement(declaration)) {
    const pattern = declaration.parent;
    const module = ts.isObjectBindingPattern(pattern) ? requiredModule(pattern.parent.initializer) : undefined;
    const name = declaration.propertyName ?? declaration.name;
    return module === undefined || !ts.isIdentifier(name) ? undefined : { module, name: name.text };
  }
  let importDeclaration: Node;
  let name: string;
  if (ts.isImportSpecifier(declaration)) {
    importDeclaration = declaration.parent.parent.parent;
    name = (declaration.propertyName ?? declaration.name).text;
  } else if (ts.isNamespaceImport(declaration)) {
    importDeclaration = declaration.parent.parent;
    name = NAMESPACE_IMPORT;
  } else if (ts.isImportClause(declaration)) {
    importDeclaration = declaration.parent;
    name = DEFAULT_IMPORT;
  } else {
    return;
  }
  if (!ts.isImportDeclaration(importDeclaration) || !ts.isStringLiteral(importDeclaration.moduleSpecifier)) return;
  return { module: importDeclaration.moduleSpecifier.text, name };
}

// `extends Model` or `extends Sequelize.Model` straight from a Sequelize package: an intermediate base
// could add getters or toJSON.
function extendsSequelizeModel(declaration: ClassDeclaration, checker: CheckerAdapter): boolean {
  const base = declaration.heritageClauses?.find((clause) => clause.token === ts.SyntaxKind.ExtendsKeyword)?.types[0]
    ?.expression;
  if (!base) return false;
  if (ts.isPropertyAccessExpression(base)) {
    const namespace = importedBinding(base.expression, checker);
    return (
      base.name.text === MODEL_BASE &&
      namespace !== undefined &&
      SEQUELIZE_PACKAGES.includes(namespace.module) &&
      (namespace.name === NAMESPACE_IMPORT || namespace.name === DEFAULT_IMPORT)
    );
  }
  const imported = importedBinding(base, checker);
  return imported !== undefined && SEQUELIZE_PACKAGES.includes(imported.module) && imported.name === MODEL_BASE;
}

// sequelize-typescript's `@Table`, which declares the attributes as decorated class members.
function hasTableDecorator(declaration: ClassDeclaration, checker: CheckerAdapter): boolean {
  return (ts.getDecorators(declaration) ?? []).some((decorator) => {
    const expression = unwrapExpression(decorator.expression);
    const callee = ts.isCallExpression(expression) ? expression.expression : expression;
    const imported = importedBinding(callee, checker);
    return imported?.module === SEQUELIZE_TYPESCRIPT && imported.name === TABLE_DECORATOR;
  });
}

// `User.init(attributes, options)` calls in the class's own file.
function initCalls(declaration: ClassDeclaration, checker: CheckerAdapter): CallExpression[] {
  const calls: CallExpression[] = [];
  (function visit(node: Node): void {
    if (ts.isCallExpression(node)) {
      const callee = unwrapExpression(node.expression);
      if (
        ts.isPropertyAccessExpression(callee) &&
        callee.name.text === INIT_METHOD &&
        ts.isIdentifier(callee.expression) &&
        symbolDeclarations(callee.expression, checker).includes(declaration)
      ) {
        calls.push(node);
      }
    }
    ts.forEachChild(node, visit);
  })(declaration.getSourceFile());
  return calls;
}

function classDefinition(declaration: ClassDeclaration, checker: CheckerAdapter): Node[] | undefined {
  if (!extendsSequelizeModel(declaration, checker)) return;
  if (hasTableDecorator(declaration, checker)) return [declaration];
  const calls = initCalls(declaration, checker);
  if (calls.length === 0 || !calls.every((call) => hasInspectableArguments(call, 0, checker))) return;
  return [declaration, ...calls];
}

// `sequelize.define('User', attributes, options)` with attributes and options the rule can read.
function defineDefinition(declaration: VariableDeclaration, checker: CheckerAdapter): Node[] | undefined {
  const value = declaration.initializer && unwrapExpression(declaration.initializer);
  if (!value || !ts.isCallExpression(value)) return;
  const callee = unwrapExpression(value.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== DEFINE_METHOD) return;
  return hasInspectableArguments(value, DEFINE_ATTRIBUTES_INDEX, checker) ? [declaration] : undefined;
}

// The nodes that together define the receiver's model, or undefined when part of the definition is
// out of view: a base class between it and Model, a missing or unreadable init, or an unknown receiver.
function modelDefinition(receiver: Expression, checker: CheckerAdapter): Node[] | undefined {
  const declarations = symbolDeclarations(receiver, checker);
  if (declarations.length !== 1) return;
  const [declaration] = declarations;
  if (declaration.getSourceFile().isDeclarationFile) return;
  if (ts.isClassDeclaration(declaration)) return classDefinition(declaration, checker);
  if (ts.isVariableDeclaration(declaration)) return defineDefinition(declaration, checker);
}

function flagIsAbsentOrFalse(object: ObjectLiteralExpression, key: string): boolean {
  const property = effectiveProperty(object, key);
  return (
    property === undefined ||
    (property !== 'unknown' &&
      ts.isPropertyAssignment(property) &&
      unwrapExpression(property.initializer).kind === ts.SyntaxKind.FalseKeyword)
  );
}

// Plain Sequelize definitions gain a default id when there is no custom primary key or opt-out.
function hasDefaultId(attributes: ObjectLiteralExpression, options: Expression | undefined, checker: CheckerAdapter) {
  const config = options && inspectableObject(options, checker);
  if (options && (!config || !flagIsAbsentOrFalse(config, 'noPrimaryKey'))) return false;
  return attributes.properties.every((property) => {
    if (!ts.isPropertyAssignment(property)) return false;
    const value = unwrapExpression(property.initializer);
    if (ts.isObjectLiteralExpression(value)) return flagIsAbsentOrFalse(value, 'primaryKey');
    return ts.isLiteralExpression(value) || isSequelizeRooted(value, checker);
  });
}

function isDeclaredAttribute(call: CallExpression, index: number, field: string, checker: CheckerAdapter): boolean {
  const [argument, options] = call.arguments.slice(index);
  const attributes = argument && inspectableObject(argument, checker);
  if (!attributes) return false;
  if (
    attributes.properties.some(
      (property) =>
        (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
        staticPropertyName(property.name) === field,
    )
  )
    return true;
  return field === 'id' && hasDefaultId(attributes, options, checker);
}

function isModelAttribute(definition: readonly Node[], field: string, checker: CheckerAdapter): boolean {
  const [model, ...initializers] = definition;
  if (ts.isVariableDeclaration(model)) {
    const call = model.initializer && unwrapExpression(model.initializer);
    return !!call && ts.isCallExpression(call) && isDeclaredAttribute(call, DEFINE_ATTRIBUTES_INDEX, field, checker);
  }
  if (
    ts.isClassDeclaration(model) &&
    model.members.some(
      (member) =>
        !!member.name &&
        staticPropertyName(member.name) === field &&
        (ts.isMethodDeclaration(member) || (ts.isPropertyDeclaration(member) && !!member.initializer)),
    )
  )
    return false;
  return (
    initializers.length > 0 &&
    initializers.every(
      (initializer) => ts.isCallExpression(initializer) && isDeclaredAttribute(initializer, 0, field, checker),
    )
  );
}

// Scans the read's file and the project files that define its model, following identifiers in the
// model's init or define arguments to the attribute definitions.
function modelCustomizesOutput(definition: readonly Node[], sourceFile: SourceFile, checker: CheckerAdapter) {
  const [model] = definition;
  if (customizesInstanceOutput(sourceFile, model, checker)) return true;
  // Every referenced declaration is followed, even in a file already scanned, so a same-file
  // `const attributes = { name: imported }` still reaches the imported definition's file.
  const followAll = new Set<SourceFile>();
  const visited = new Set<Node>();
  const queue = [...definition];
  while (queue.length > 0) {
    const declaration = queue.pop();
    if (!declaration || visited.has(declaration)) continue;
    visited.add(declaration);
    const file = declaration.getSourceFile();
    if (file.isDeclarationFile) continue;
    if (customizesInstanceOutput(file, model, checker)) return true;
    const followed = ts.isVariableDeclaration(declaration)
      ? declaration.initializer
      : ts.isCallExpression(declaration)
        ? declaration
        : undefined;
    if (!followed) continue;
    queueReferencedDeclarations(followed, checker, followAll, queue);
  }
  return false;
}

// Parentheses and TypeScript-only wrappers such as `as User[]`, `satisfies` and `!`.
function isExpressionWrapper(node: Node): boolean {
  return (
    ts.isParenthesizedExpression(node) ||
    ts.isAsExpression(node) ||
    ts.isSatisfiesExpression(node) ||
    ts.isNonNullExpression(node) ||
    ts.isTypeAssertionExpression(node)
  );
}

function checkSequelizeMissingRaw(call: CallExpression, sourceFile: SourceFile, context: PerformanceRuleContext): void {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const method = callee.name.text;
  const optionsIndex = READ_OPTIONS_INDEX.get(method);
  if (optionsIndex === undefined) return;
  const { checker } = context;
  if (!declaredInPackage(callee, checker, SEQUELIZE_PACKAGES)) return;
  if (!lacksShapeOptions(call.arguments[optionsIndex], checker)) return;
  let outer: Node = call;
  while (outer.parent && (ts.isAwaitExpression(outer.parent) || isExpressionWrapper(outer.parent))) {
    outer = outer.parent;
  }
  let definition: Node[] | undefined;
  const isAttribute = (field: string) => {
    definition ??= modelDefinition(callee.expression, checker);
    return !!definition && isModelAttribute(definition, field, checker);
  };
  if (!readReachesOutput(outer, method, { checker, isAttribute })) return;
  definition ??= modelDefinition(callee.expression, checker);
  if (!definition || modelCustomizesOutput(definition, sourceFile, checker)) return;
  context.report(
    call,
    RULE_ID,
    'Sequelize read query is returned or serialized without raw: true, paying full model instance construction overhead.',
  );
}

export { checkSequelizeMissingRaw };
