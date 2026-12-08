import { ts } from '../engine/compiler.js';
import { standardInterface } from '../collections/repeated.js';
import {
  constInitializer,
  effectiveProperty,
  isUnshadowedGlobal,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type { Block, CallExpression, Expression, Identifier, Node, SourceFile } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import { isLoopStatement } from '../../shared/analysis/ast-helpers.js';

const ARRAY_LOOP_METHODS = new Set(['forEach', 'map', 'reduce', 'flatMap', 'filter']);
const MAX_SOURCE_DEPTH = 3;

// `Promise.all(...)`, `Promise['all'](...)` or `(JSON).stringify(...)` on the unshadowed global.
function isGlobalMethodCall(call: CallExpression, global: string, method: string, checker: CheckerAdapter): boolean {
  const callee = unwrapExpression(call.expression);
  return (
    (ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee)) &&
    staticMemberName(callee) === method &&
    isUnshadowedGlobal(unwrapExpression(callee.expression), global, checker)
  );
}

function isArrayIterationCallback(node: Node): boolean {
  if (!ts.isArrowFunction(node) && !ts.isFunctionExpression(node)) return false;
  const parent = node.parent;
  if (!parent || !ts.isCallExpression(parent) || !ts.isPropertyAccessExpression(parent.expression)) return false;
  return ARRAY_LOOP_METHODS.has(parent.expression.name.text) && parent.arguments[0] === node;
}

function enclosingLoop(node: Node): Node | undefined {
  let current: Node | undefined = node.parent;
  while (current) {
    if (isLoopStatement(current)) return current;
    if (isArrayIterationCallback(current)) return current.parent;
    if (ts.isFunctionLike(current)) return undefined;
    current = current.parent;
  }
  return undefined;
}

function containsMatchingNode(root: Node, predicate: (node: Node) => boolean, stopAtFunctions = true): boolean {
  let found = false;
  function visit(node: Node): void {
    if (found) return;
    if (predicate(node)) {
      found = true;
      return;
    }
    if (stopAtFunctions && node !== root && ts.isFunctionLike(node)) return;
    ts.forEachChild(node, visit);
  }
  visit(root);
  return found;
}

// The initializer of a local `const` that `identifier` names directly or destructures, as in
// `const ids = req.body.ids` or `const { ids } = req.body`.
function constSource(identifier: Identifier, checker: CheckerAdapter): Expression | undefined {
  const declaration = valueSymbol(identifier, checker)?.declarations?.[0];
  if (!declaration || declaration.getSourceFile() !== identifier.getSourceFile()) return;
  const variable =
    ts.isBindingElement(declaration) && ts.isObjectBindingPattern(declaration.parent) && !declaration.dotDotDotToken
      ? declaration.parent.parent
      : declaration;
  if (!ts.isVariableDeclaration(variable) || !ts.isVariableDeclarationList(variable.parent)) return;
  if ((variable.parent.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const) return;
  const initializer = unwrapExpression(variable.initializer);
  return initializer && !ts.isFunctionLike(initializer) ? initializer : undefined;
}

// Cache syntax only so a watch build that reuses the tree with a new checker sees current symbols.
const scopeIdentifiers = new WeakMap<Block | SourceFile, Map<string, Identifier[]>>();

function identifiersByName(scope: Block | SourceFile): Map<string, Identifier[]> {
  const known = scopeIdentifiers.get(scope);
  if (known) return known;
  const byName = new Map<string, Identifier[]>();
  function visit(node: Node): void {
    if (ts.isIdentifier(node)) {
      const sameName = byName.get(node.text);
      if (sameName) sameName.push(node);
      else byName.set(node.text, [node]);
    }
    ts.forEachChild(node, visit);
  }
  visit(scope);
  scopeIdentifiers.set(scope, byName);
  return byName;
}

function valueSymbol(identifier: Identifier, checker: CheckerAdapter) {
  const parent = identifier.parent;
  return ts.isShorthandPropertyAssignment(parent) && parent.name === identifier
    ? checker.getShorthandAssignmentValueSymbol(parent)
    : checker.getSymbolAtLocation(identifier);
}

function referenceSymbol(reference: Identifier, checker: CheckerAdapter) {
  const specifier = reference.parent;
  if (!ts.isExportSpecifier(specifier)) return valueSymbol(reference, checker);
  const statement = specifier.parent.parent;
  if (specifier.isTypeOnly || statement.isTypeOnly || statement.moduleSpecifier) return;
  const exported = checker.getSymbolAtLocation(specifier.name);
  return exported && exported.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(exported) : exported;
}

// A local const object or array can still change through another reference or a module export.
function singleUseConstValue(expression: Expression, checker: CheckerAdapter, depth = 0): Expression | undefined {
  const value = unwrapExpression(expression);
  if (!ts.isIdentifier(value)) return value;
  if (depth >= MAX_SOURCE_DEPTH) return;
  const symbol = valueSymbol(value, checker);
  const declaration = symbol?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || declaration.getSourceFile() !== value.getSourceFile())
    return;
  const initializer = constInitializer(value, checker);
  if (!initializer || (ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export) !== 0) return;
  const references = identifiersByName(value.getSourceFile()).get(value.text) ?? [];
  if (
    references.some(
      (reference) =>
        reference !== value && reference !== declaration.name && referenceSymbol(reference, checker) === symbol,
    )
  )
    return;
  return singleUseConstValue(initializer, checker, depth + 1);
}

function isDirectSerializationOutput(statement: Node, serialize: CallExpression, checker: CheckerAdapter): boolean {
  if (ts.isReturnStatement(statement)) return unwrapExpression(statement.expression) === serialize;
  if (!ts.isExpressionStatement(statement)) return false;
  const output = unwrapExpression(statement.expression);
  if (!ts.isCallExpression(output) || output.arguments.length !== 1) return false;
  const callee = unwrapExpression(output.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    ts.isIdentifier(callee.expression) &&
    callee.name.text === 'push' &&
    unwrapExpression(output.arguments[0]) === serialize &&
    standardInterface(output, checker) === 'Array'
  );
}

function freshSelectedProperty(
  value: Expression,
  serialize: CallExpression,
  checker: CheckerAdapter,
): Expression | undefined {
  const selected = unwrapExpression(value);
  if (!ts.isPropertyAccessExpression(selected) && !ts.isElementAccessExpression(selected)) return;
  const receiver = unwrapExpression(selected.expression);
  const key = staticMemberName(selected);
  if (!ts.isIdentifier(receiver) || key === undefined) return;
  const statement = serialize.parent && ts.findAncestor(serialize, (node) => node.parent && ts.isBlock(node.parent));
  if (!statement || !ts.isBlock(statement.parent) || !isDirectSerializationOutput(statement, serialize, checker))
    return;
  const statements = statement.parent.statements;
  const previous = statements.find((candidate, index) => statements[index + 1] === statement);
  if (!previous || !ts.isVariableStatement(previous) || previous.declarationList.declarations.length !== 1) return;
  if (valueSymbol(receiver, checker)?.declarations?.[0] !== previous.declarationList.declarations[0]) return;
  const source = constSource(receiver, checker);
  if (!source || !ts.isObjectLiteralExpression(source)) return;
  const property = effectiveProperty(source, key);
  if (!property || property === 'unknown') return;
  if (ts.isPropertyAssignment(property)) return property.initializer;
  if (ts.isShorthandPropertyAssignment(property)) return property.name;
}

export {
  ARRAY_LOOP_METHODS,
  MAX_SOURCE_DEPTH,
  freshSelectedProperty,
  constSource,
  containsMatchingNode,
  enclosingLoop,
  identifiersByName,
  isGlobalMethodCall,
  singleUseConstValue,
  valueSymbol,
};
