import { ts, isDefaultLibrary } from '../../shared/analysis/compiler.js';
import { staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { findRepeatOwner, isStandardArrayCall, outerExpression } from './repeated.js';
import {
  BOUNDED_COLLECTION_REASON,
  collectionProvenance,
  repeatProvenance,
} from '../analysis/collection-provenance.js';
import { isDotSplitCall } from './collection-bounds.js';
import {
  arrays,
  externalBinding,
  isObjectAssign,
  nativeCollection,
  sameIdentifier,
  smallLiteralLimit,
  typeParts,
  writtenBindings,
} from './collection-bindings.js';
import type {
  BinaryExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralElementLike,
  ParameterDeclaration,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter } from '../../shared/types.js';
import type { ObjectAssignCopy } from '../types/collections.js';
import type { RepeatOwner } from '../types/repeat-owner.js';

function emptySpreadSource(expression: Expression): boolean {
  const value = ts.skipOuterExpressions(expression);
  return (
    (ts.isArrayLiteralExpression(value) && value.elements.length === 0) ||
    (ts.isStringLiteralLike(value) && value.text === '')
  );
}

export function addsAnotherItem(elements: readonly Node[], copied: Node): boolean {
  return elements.some(
    (element) => element !== copied && (!ts.isSpreadElement(element) || !emptySpreadSource(element.expression)),
  );
}

// In [...acc, ...group.rows] both the group count and the number of rows per group can vary.
// A tuple, an untyped value or a spread from outside this iteration is weaker evidence.
export function copiesNestedArray(
  input: Expression,
  copied: Node,
  item: ParameterDeclaration | undefined,
  checker: CheckerAdapter,
): boolean {
  if (!item || !ts.isSpreadElement(copied) || !ts.isArrayLiteralExpression(copied.parent)) return false;
  if (ts.isArrayLiteralExpression(input) && !input.elements.some(ts.isSpreadElement)) return false;
  const isArray = (value: Expression) =>
    typeParts(checker.getTypeAtLocation(value)).every((part) => checker.isArrayType(part));
  return copied.parent.elements.some((element) => {
    if (element === copied || !ts.isSpreadElement(element)) return false;
    const value = ts.skipOuterExpressions(element.expression);
    const origin = ts.isPropertyAccessExpression(value) ? ts.skipOuterExpressions(value.expression) : value;
    if (!ts.isIdentifier(origin)) return false;
    const binding = checker.getSymbolAtLocation(origin);
    return (
      binding?.valueDeclaration === item &&
      !writtenBindings(item.parent, checker).reassigned.has(binding) &&
      isArray(value) &&
      isArray(input)
    );
  });
}

// `target.concat(...)` that adds at least one item. Returns the copied receiver.
export function growingConcat(result: Expression, isTarget: (receiver: Expression) => boolean): Expression | undefined {
  if (
    !ts.isCallExpression(result) ||
    !ts.isPropertyAccessExpression(result.expression) ||
    result.expression.name.text !== 'concat' ||
    ts.isOptionalChain(result)
  )
    return;
  const receiver = ts.skipOuterExpressions(result.expression.expression);
  const addsItems = result.arguments.some((argument) => {
    if (ts.isSpreadElement(argument)) return !emptySpreadSource(argument.expression);
    const value = ts.skipOuterExpressions(argument);
    return !ts.isArrayLiteralExpression(value) || value.elements.length > 0;
  });
  return addsItems && isTarget(receiver) ? receiver : undefined;
}

function growingArrayCopy(result: Expression, target: Identifier): boolean {
  if (ts.isCallExpression(result)) {
    return growingConcat(result, (receiver) => sameIdentifier(receiver, target)) !== undefined;
  }
  if (!ts.isArrayLiteralExpression(result)) return false;
  const copied = result.elements.find((element) => {
    if (!ts.isSpreadElement(element)) return false;
    const value = ts.skipOuterExpressions(element.expression);
    return ts.isIdentifier(value) && value.text === target.text;
  });
  return copied !== undefined && addsAnotherItem(result.elements, copied);
}

function smallKeyDomain(expression: Expression, checker: CheckerAdapter): boolean {
  const type = checker.getTypeAtLocation(expression);
  const alternatives = typeParts(type);
  return (
    alternatives.length <= smallLiteralLimit &&
    alternatives.every(
      (alternative) =>
        alternative.flags &
        (ts.TypeFlags.Literal | ts.TypeFlags.UniqueESSymbol | ts.TypeFlags.Null | ts.TypeFlags.Undefined),
    )
  );
}

// A computed key that can differ between steps grows the object; fixed keys only overwrite.
export function addsDynamicKey(
  properties: readonly ObjectLiteralElementLike[],
  varies: (expression: Expression) => boolean,
  checker: CheckerAdapter,
): boolean {
  return properties.some(
    (property) =>
      property.name &&
      ts.isComputedPropertyName(property.name) &&
      varies(property.name.expression) &&
      !smallKeyDomain(property.name.expression, checker),
  );
}

// `Object.assign({}, target, { ... })` copies the target into a fresh object just like a spread
// does.
export function objectAssignCopy(
  result: Expression,
  isTarget: (expression: Expression) => boolean,
  checker: CheckerAdapter,
): ObjectAssignCopy | undefined {
  if (!ts.isCallExpression(result) || ts.isOptionalChain(result)) return;
  const [fresh, copied, ...added] = result.arguments.map((argument) => ts.skipOuterExpressions(argument));
  if (!fresh || !ts.isObjectLiteralExpression(fresh) || fresh.properties.length > 0 || !copied || !isTarget(copied))
    return;
  if (added.length === 0 || !added.every(ts.isObjectLiteralExpression) || !isObjectAssign(result, checker)) return;
  return { copied, properties: added.flatMap((literal) => literal.properties) };
}

// Only bindings declared inside the loop or callback can hold a different key on each step.
function usesBindingWithin(expression: Expression, owner: Node, checker: CheckerAdapter): boolean {
  function visit(node: Node): true | undefined {
    if (ts.isIdentifier(node)) {
      const binding = checker.getSymbolAtLocation(node)?.valueDeclaration;
      if (
        binding &&
        binding.getSourceFile() === owner.getSourceFile() &&
        binding.pos >= owner.pos &&
        binding.end <= owner.end
      )
        return true;
    }
    return ts.forEachChild(node, visit);
  }
  return visit(expression) === true;
}

function growingObjectCopy(
  result: Expression,
  target: Identifier,
  owner: RepeatOwner,
  checker: CheckerAdapter,
): boolean {
  const isTarget = (expression: Expression) => sameIdentifier(ts.skipOuterExpressions(expression), target);
  const varies = (expression: Expression) => usesBindingWithin(expression, owner, checker);
  if (ts.isObjectLiteralExpression(result)) {
    const copied = result.properties.some(
      (property) => ts.isSpreadAssignment(property) && isTarget(property.expression),
    );
    return copied && addsDynamicKey(result.properties, varies, checker);
  }
  const assigned = objectAssignCopy(result, isTarget, checker);
  return assigned !== undefined && addsDynamicKey(assigned.properties, varies, checker);
}

// Returning from a callback such as forEach ends only the current invocation. Predicate
// methods can stop on its return value, so keep their existing conservative treatment.
const continuingCallbacks = new Set([
  'forEach',
  'map',
  'flatMap',
  'filter',
  'reduce',
  'reduceRight',
  'sort',
  'toSorted',
]);

function isImmediateExit(statement: Node | undefined, owner: RepeatOwner): boolean {
  if (!statement) return false;
  if (!ts.isReturnStatement(statement)) return ts.isThrowStatement(statement) || ts.isBreakStatement(statement);
  if (!ts.isFunctionExpression(owner) && !ts.isArrowFunction(owner)) return true;
  const parent = outerExpression(owner).parent;
  return !ts.isCallExpression(parent) || !continuingCallbacks.has(staticMemberName(parent.expression) ?? '');
}

function exitsLoopImmediately(assignment: BinaryExpression, owner: RepeatOwner): boolean {
  const statement = assignment.parent;
  if (!ts.isExpressionStatement(statement) || !ts.isBlock(statement.parent)) return false;
  const statements = statement.parent.statements;
  const index = statements.indexOf(statement);
  if (index >= 0 && index + 1 < statements.length && isImmediateExit(statements[index + 1], owner)) {
    return statement.parent.parent === owner || ts.isIfStatement(statement.parent.parent);
  }
  // If the assignment is the last statement of an `if` block immediately followed by `return`/`break`/`throw`.
  if (index === statements.length - 1 && ts.isIfStatement(statement.parent.parent)) {
    const ifStmt = statement.parent.parent;
    if (ts.isBlock(ifStmt.parent)) {
      const parentStmts = ifStmt.parent.statements;
      const ifIndex = parentStmts.indexOf(ifStmt);
      if (ifIndex >= 0 && ifIndex + 1 < parentStmts.length && isImmediateExit(parentStmts[ifIndex + 1], owner)) {
        return true;
      }
    }
  }
  return false;
}

function isDotSplitLoop(owner: RepeatOwner, checker: CheckerAdapter): boolean {
  if (!ts.isForOfStatement(owner)) return false;
  const expr = ts.skipOuterExpressions(owner.expression);
  if (isDotSplitCall(expr)) return true;
  if (ts.isIdentifier(expr)) {
    const decl = checker.getSymbolAtLocation(expr)?.valueDeclaration;
    if (decl && ts.isVariableDeclaration(decl) && decl.initializer && decl.parent.flags & ts.NodeFlags.Const) {
      return isDotSplitCall(ts.skipOuterExpressions(decl.initializer));
    }
  }
  return false;
}

function plainLoopItem(node: Expression): boolean {
  const value = ts.skipOuterExpressions(node);
  return (
    ts.isStringLiteralLike(value) ||
    ts.isNumericLiteral(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  );
}

function singleArraySeed(declaration: Node | undefined, owner: Node): number | undefined {
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  const list = declaration.parent;
  if (!ts.isVariableDeclarationList(list) || list.declarations.length !== 1) return;
  const statement = list.parent;
  // Sibling AST statement ranges meet at the end of the previous statement, including intervening trivia.
  if (!ts.isVariableStatement(statement) || statement.parent !== owner.parent || statement.end !== owner.pos) return;
  const seed = ts.skipOuterExpressions(declaration.initializer);
  if (
    ts.isArrayLiteralExpression(seed) &&
    seed.elements.length <= smallLiteralLimit &&
    seed.elements.every(plainLoopItem)
  )
    return seed.elements.length;
}

function onlyLoopStatement(body: Node, statement: Node): boolean {
  return body === statement || (ts.isBlock(body) && body.statements.length === 1 && body.statements[0] === statement);
}

function fixedLoopCopy(
  assignment: BinaryExpression,
  owner: RepeatOwner,
  result: Expression,
  declaration: Node | undefined,
): boolean {
  if (
    !ts.isForOfStatement(owner) ||
    owner.awaitModifier ||
    !ts.isExpressionStatement(assignment.parent) ||
    !onlyLoopStatement(owner.statement, assignment.parent) ||
    !ts.isArrayLiteralExpression(result)
  )
    return false;
  const seedSize = singleArraySeed(declaration, owner);
  if (seedSize === undefined || !ts.isVariableDeclarationList(owner.initializer)) return false;
  const items = ts.skipOuterExpressions(owner.expression);
  const item = owner.initializer.declarations[0]?.name;
  if (!item || !ts.isIdentifier(item) || !ts.isArrayLiteralExpression(items)) return false;
  if (seedSize + items.elements.length * (result.elements.length - 1) > smallLiteralLimit) return false;
  if (!items.elements.every(plainLoopItem)) return false;
  const spreads = result.elements.filter(ts.isSpreadElement);
  return (
    spreads.length === 1 &&
    result.elements.every(
      (element) => element === spreads[0] || sameIdentifier(element, item) || plainLoopItem(element),
    )
  );
}

// Paths built from a leaf back to its root grow with tree depth. Appending
// instead of prepending would reverse the path.
function prependsAncestor(owner: RepeatOwner, result: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isWhileStatement(owner) || !ts.isBlock(owner.statement) || !ts.isArrayLiteralExpression(result)) return false;
  const [label, previous] = result.elements;
  if (result.elements.length !== 2 || !ts.isPropertyAccessExpression(label) || !ts.isSpreadElement(previous))
    return false;
  const item = label.expression;
  if (!ts.isIdentifier(item)) return false;
  const declaration = checker.getSymbolAtLocation(item)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || declaration.parent.parent.parent !== owner.statement)
    return false;
  const lookup = declaration.initializer;
  if (
    !lookup ||
    !ts.isCallExpression(lookup) ||
    !ts.isPropertyAccessExpression(lookup.expression) ||
    lookup.expression.name.text !== 'find' ||
    !isStandardArrayCall(lookup, checker)
  )
    return false;
  const step = owner.statement.statements.at(-1);
  if (!step || !ts.isExpressionStatement(step) || !ts.isBinaryExpression(step.expression)) return false;
  const { left, operatorToken, right } = step.expression;
  if (
    operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
    !ts.isIdentifier(left) ||
    !ts.isPropertyAccessExpression(right) ||
    !/^parent(?:Id|Key)$/i.test(right.name.text) ||
    !sameIdentifier(right.expression, item)
  )
    return false;
  const [predicate] = lookup.arguments;
  if (!predicate || !ts.isArrowFunction(predicate) || !ts.isBinaryExpression(predicate.body)) return false;
  const test = predicate.body;
  return (
    test.operatorToken.kind === ts.SyntaxKind.EqualsEqualsEqualsToken &&
    ts.isIdentifier(test.right) &&
    checker.getSymbolAtLocation(test.right)?.valueDeclaration === checker.getSymbolAtLocation(left)?.valueDeclaration
  );
}

// A loop that awaits one `fetch` per iteration is paced by the network round trip, which costs far more
// than copying the page results accumulated so far.
function awaitsFetchEachIteration(owner: RepeatOwner, checker: CheckerAdapter): boolean {
  if (!ts.isIterationStatement(owner, false)) return false;
  function visit(node: Node): boolean {
    if (ts.isFunctionLike(node) || ts.isClassLike(node)) return false;
    if (ts.isAwaitExpression(node)) {
      const call = ts.skipOuterExpressions(node.expression);
      if (ts.isCallExpression(call) && ts.isIdentifier(call.expression) && call.expression.text === 'fetch') {
        const declaration = checker.getSymbolAtLocation(call.expression)?.valueDeclaration;
        if (!declaration || isDefaultLibrary(checker, declaration.getSourceFile())) return true;
      }
    }
    return ts.forEachChild(node, (child) => visit(child) || undefined) === true;
  }
  return visit(owner.statement);
}

const ANCESTOR_COPY_MESSAGE =
  'Each step copies the accumulated path. For deep trees, append to a fresh array and reverse it once after the walk if intermediate paths are unobserved.';
const ARRAY_COPY_MESSAGE =
  'Each iteration copies the whole accumulated array before adding items, which takes quadratic time. Append in place with `result.push(...items)` on one fresh array if earlier versions are unobserved.';
const OBJECT_COPY_MESSAGE =
  'Each iteration copies the whole accumulated object before adding keys, which takes quadratic time. Assign in place with `result[key] = value` on one fresh object if earlier versions are unobserved.';

function copyMessage(copiesArray: boolean, ancestorPath: boolean): string {
  if (ancestorPath) return ANCESTOR_COPY_MESSAGE;
  return copiesArray ? ARRAY_COPY_MESSAGE : OBJECT_COPY_MESSAGE;
}

interface CopyReasonInput {
  assignment: BinaryExpression;
  owner: RepeatOwner;
  result: Expression;
  symbol: SymbolAdapter;
  copiesArray: boolean;
  ancestorPath: boolean;
}

function copyReason(input: CopyReasonInput, context: PerformanceRuleContext): string | undefined {
  const { assignment, owner, result, symbol, copiesArray, ancestorPath } = input;
  if (ancestorPath) return 'The loop follows parent links. The number of copies depends on the depth of one path.';
  if (awaitsFetchEachIteration(owner, context.checker))
    return 'Each iteration waits for a network request, so the copy is small next to the request that supplies the next items.';
  if (copiesArray && fixedLoopCopy(assignment, owner, result, symbol.valueDeclaration))
    return 'The loop starts with a short literal array and only copies a proven small number of elements.';
  // The accumulator as a whole, so every addition and how often it repeats count towards its size.
  const isBounded =
    repeatProvenance(assignment, context).size === 'bounded' &&
    collectionProvenance(assignment.left, context).size === 'bounded';
  return isBounded ? BOUNDED_COLLECTION_REASON : undefined;
}

export function checkCollectionAssignment(assignment: BinaryExpression, context: PerformanceRuleContext): void {
  if (assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken || !ts.isIdentifier(assignment.left)) return;
  const target = assignment.left;
  const result = ts.skipOuterExpressions(assignment.right);
  const { checker } = context;
  const copiesArray = growingArrayCopy(result, target);
  if (!copiesArray && !ts.isObjectLiteralExpression(result) && !ts.isCallExpression(result)) return;
  const owner = findRepeatOwner(assignment, checker);
  if (!owner || exitsLoopImmediately(assignment, owner) || isDotSplitLoop(owner, checker)) return;
  const symbol = externalBinding(target, owner, checker);
  if (!symbol) return;
  if (copiesArray) {
    if (!nativeCollection(target, arrays, checker)) return;
    if (ts.isCallExpression(result) && !isStandardArrayCall(result, checker)) return;
  } else if (!growingObjectCopy(result, target, owner, checker)) return;
  const writes = writtenBindings(owner, checker);
  if (writes.mutated.has(symbol) || writes.passed.has(symbol) || writes.reassigned.get(symbol) !== target) return;
  const ancestorPath = copiesArray && prependsAncestor(owner, result, checker);
  context.report(
    assignment,
    'loop-copy-accumulator',
    copyMessage(copiesArray, ancestorPath),
    copyReason({ assignment, owner, result, symbol, copiesArray, ancestorPath }, context),
  );
}
