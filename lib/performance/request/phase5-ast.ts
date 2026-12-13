import { ts } from '../../shared/analysis/compiler.js';
import { standardInterface } from '../collections/repeated.js';
import {
  effectiveProperty,
  identifiersByName,
  isUnshadowedGlobal,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type { BindingName, CallExpression, Expression, Identifier, Node, Statement } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import { hasBitMask, isLoopStatement } from '../../shared/analysis/ast-helpers.js';

const ARRAY_LOOP_METHODS = new Set(['forEach', 'map', 'reduce', 'flatMap', 'filter']);
const MAX_SOURCE_DEPTH = 3;
const MAX_BRANCH_SCOPE_SPAN = 4096;

function bindingIdentifiers(name: BindingName, into: Identifier[]): Identifier[] {
  if (ts.isIdentifier(name)) into.push(name);
  else
    for (const element of name.elements) if (!ts.isOmittedExpression(element)) bindingIdentifiers(element.name, into);
  return into;
}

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
  if (!hasBitMask(variable.parent.flags, ts.NodeFlags.BlockScoped, ts.NodeFlags.Const)) return;
  const initializer = unwrapExpression(variable.initializer);
  return initializer && !ts.isFunctionLike(initializer) ? initializer : undefined;
}

function valueSymbol(identifier: Identifier, checker: CheckerAdapter) {
  const parent = identifier.parent;
  return ts.isShorthandPropertyAssignment(parent) && parent.name === identifier
    ? checker.getShorthandAssignmentValueSymbol(parent)
    : checker.getSymbolAtLocation(identifier);
}

function soleAssignment(branch: Statement | undefined) {
  const statement = branch && ts.isBlock(branch) && branch.statements.length === 1 ? branch.statements[0] : branch;
  if (!statement || !ts.isExpressionStatement(statement)) return;
  const expression = unwrapExpression(statement.expression);
  if (
    ts.isBinaryExpression(expression) &&
    expression.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    ts.isIdentifier(expression.left)
  )
    return { target: expression.left, value: expression.right };
}

// A loop-local let initialized on each branch and read immediately afterward cannot carry a previous item's value.
function conditionalAssignments(identifier: Identifier, loop: Node, checker: CheckerAdapter): readonly Expression[] {
  const binding = valueSymbol(identifier, checker);
  const declaration = binding?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || declaration.initializer) return [];
  const list = declaration.parent;
  if (
    !ts.isVariableDeclarationList(list) ||
    !hasBitMask(list.flags, ts.NodeFlags.BlockScoped, ts.NodeFlags.Let) ||
    list.declarations.length !== 1
  )
    return [];
  const declarationStatement = list.parent;
  const block = declarationStatement.parent;
  if (
    !ts.isVariableStatement(declarationStatement) ||
    !ts.isBlock(block) ||
    block.pos < loop.pos ||
    block.end > loop.end ||
    block.end - block.pos > MAX_BRANCH_SCOPE_SPAN
  )
    return [];
  const index = block.statements.indexOf(declarationStatement);
  const choice = block.statements[index + 1];
  const use = ts.findAncestor(identifier, (ancestor) => ancestor.parent === block);
  if (!choice || !ts.isIfStatement(choice) || !use || block.statements[index + 2] !== use) return [];
  const first = soleAssignment(choice.thenStatement);
  const second = soleAssignment(choice.elseStatement);
  if (
    !first ||
    !second ||
    valueSymbol(first.target, checker) !== binding ||
    valueSymbol(second.target, checker) !== binding
  )
    return [];
  const references = identifiersByName(block).get(identifier.text) ?? [];
  // A read before serialization could hand the object to a mutator, even without rebinding it.
  function nonMutatingRead(reference: Identifier): boolean {
    const parent = reference.parent;
    if (ts.isTypeOfExpression(parent)) return true;
    if (ts.isConditionalExpression(parent)) {
      const alternate =
        reference === parent.whenTrue ? parent.whenFalse : reference === parent.whenFalse ? parent.whenTrue : undefined;
      if (alternate && alternate.pos <= identifier.pos && alternate.end >= identifier.end) return true;
    }
    return (
      ts.isBinaryExpression(parent) &&
      (parent.operatorToken.kind === ts.SyntaxKind.EqualsEqualsEqualsToken ||
        parent.operatorToken.kind === ts.SyntaxKind.ExclamationEqualsEqualsToken) &&
      reference === parent.left &&
      (ts.isStringLiteralLike(parent.right) ||
        (ts.isIdentifier(parent.right) &&
          parent.right.text === 'undefined' &&
          isUnshadowedGlobal(parent.right, 'undefined', checker)))
    );
  }
  if (
    references.some(
      (reference) =>
        reference !== declaration.name &&
        reference !== first.target &&
        reference !== second.target &&
        valueSymbol(reference, checker) === binding &&
        (ts.isAssignmentTarget(reference) || (reference.pos < identifier.pos && !nonMutatingRead(reference))),
    )
  )
    return [];
  return [first.value, second.value];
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

// Additional references can create aliases or modify the initializer before this use.
function singleUseConstSource(reference: Identifier, checker: CheckerAdapter): Expression | undefined {
  const source = constSource(reference, checker);
  if (!source) return;
  const binding = valueSymbol(reference, checker);
  const declaration = binding?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  const references = identifiersByName(reference.getSourceFile()).get(reference.text) ?? [];
  if (
    references.some((node) => node !== declaration.name && node !== reference && valueSymbol(node, checker) === binding)
  )
    return;
  return source;
}

export {
  singleUseConstSource,
  ARRAY_LOOP_METHODS,
  MAX_SOURCE_DEPTH,
  bindingIdentifiers,
  conditionalAssignments,
  freshSelectedProperty,
  constSource,
  containsMatchingNode,
  enclosingLoop,
  identifiersByName,
  isGlobalMethodCall,
  valueSymbol,
};
