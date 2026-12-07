// sequelize-missing-raw: a Sequelize read whose model instances are only returned or serialized,
// where `raw: true` would skip building them. Modeled on mongoose-missing-lean.
import { ts } from '../engine/compiler.js';
import { outsideWrappers } from '../query-loops/query-results.js';
import { declaredInPackage, symbolDeclarations } from '../schema/ts-helpers.js';
import { constInitializer, staticPropertyName, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { bindingUses, mayWriteLimit } from './http-options-writes.js';
import { initializedVariable, isDirectReadReturnOrSerialize, isVariableReturnedOrSerialized } from './mongoose-lean.js';
import type { CallExpression, Expression, Node, PropertyAccessExpression, SourceFile } from 'typescript';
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
const ARRAY_READ = 'findAll';
const COUNTED_READ = 'findAndCountAll';
// Any `raw` or `plain` value is a deliberate choice, and raw would flatten `include` rows into dotted
// keys, so a read that sets any of these is left alone.
const SHAPE_OPTIONS = ['raw', 'plain', 'include'];
const MAX_OPTIONS_DEPTH = 8;
// Getters, virtual attributes and a custom toJSON exist only on model instances, so raw rows would
// change the output.
const INSTANCE_OUTPUT_NAMES = new Set(['VIRTUAL', 'toJSON', 'getterMethods']);
const GETTER_OPTION = 'get';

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
  if (!ts.isMethodDeclaration(node) && !ts.isPropertyAssignment(node)) return false;
  return ts.isObjectLiteralExpression(node.parent) && staticPropertyName(node.name) === GETTER_OPTION;
}

function customizesInstanceOutput(sourceFile: SourceFile): boolean {
  function visit(node: Node): boolean {
    if (ts.isIdentifier(node) && INSTANCE_OUTPUT_NAMES.has(node.text)) return true;
    if (isGetterDefinition(node)) return true;
    return ts.forEachChild(node, visit) === true;
  }
  return visit(sourceFile);
}

// The read's file and the project files that declare its model, following the model's initializer
// such as `sequelize.define('User', attributes)` to the attribute definitions.
function modelCustomizesOutput(callee: PropertyAccessExpression, sourceFile: SourceFile, checker: CheckerAdapter) {
  if (customizesInstanceOutput(sourceFile)) return true;
  const checkedFiles = new Set<SourceFile>([sourceFile]);
  const queue = [...symbolDeclarations(callee.expression, checker)];
  while (queue.length > 0) {
    const declaration = queue.pop();
    if (!declaration) continue;
    const file = declaration.getSourceFile();
    if (file.isDeclarationFile) continue;
    if (!checkedFiles.has(file)) {
      checkedFiles.add(file);
      if (customizesInstanceOutput(file)) return true;
    }
    if (!ts.isVariableDeclaration(declaration) || !declaration.initializer) continue;
    (function collectIdentifiers(node: Node): void {
      if (ts.isIdentifier(node)) {
        for (const target of symbolDeclarations(node, checker)) {
          const targetFile = target.getSourceFile();
          if (!targetFile.isDeclarationFile && !checkedFiles.has(targetFile)) queue.push(target);
        }
        return;
      }
      ts.forEachChild(node, collectIdentifiers);
    })(declaration.initializer);
  }
  return false;
}

// A findAndCountAll result is `{ rows, count }`: reading its members could reach instance methods
// on the rows, so only the whole result returned or serialized counts.
function readsCountedResultMembers(outer: Node, checker: CheckerAdapter): boolean {
  const declaration = initializedVariable(outer);
  if (!declaration) return false;
  return bindingUses(declaration, checker).some((use) => {
    const reference = outsideWrappers(use);
    const parent = reference.parent;
    return (
      (ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) && parent.expression === reference
    );
  });
}

function isReturnedOrSerialized(outer: Node, method: string, checker: CheckerAdapter): boolean {
  if (isDirectReadReturnOrSerialize(outer)) return true;
  const declaration = initializedVariable(outer);
  if (!declaration) return false;
  if (method === COUNTED_READ && readsCountedResultMembers(outer, checker)) return false;
  return isVariableReturnedOrSerialized(declaration, checker, method === ARRAY_READ);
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
  while (outer.parent && (ts.isAwaitExpression(outer.parent) || ts.isParenthesizedExpression(outer.parent))) {
    outer = outer.parent;
  }
  if (!isReturnedOrSerialized(outer, method, checker)) return;
  if (modelCustomizesOutput(callee, sourceFile, checker)) return;
  context.report(
    call,
    RULE_ID,
    'Sequelize read query is returned or serialized without raw: true, paying full model instance construction overhead.',
  );
}

export { checkSequelizeMissingRaw };
