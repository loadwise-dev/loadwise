import { constInitializer } from '../../shared/analysis/ast-semantics.js';
import { ts } from '../../shared/analysis/compiler.js';
import { identifiersByName, valueSymbol } from '../request/phase5-ast.js';
import { arraySizeBound } from './collection-bounds.js';
import { smallLiteralLimit } from './collection-bindings.js';
import { findRepeatOwner, isStandardArrayCall, outerExpression } from './repeated.js';
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter, TypeAdapter } from '../../shared/types.js';
import type { MethodCall } from '../types/method-call.js';
import type {
  Block,
  CallExpression,
  Expression,
  Identifier,
  PropertyAccessExpression,
  SourceFile,
  Statement,
  SyntaxKind,
  VariableStatement,
  WhileStatement,
} from 'typescript';

// `0 < queue.length` reads as `queue.length > 0` once the operands swap sides. The kinds are read per call because
// the native engine swaps `ts` after modules load and numbers its SyntaxKind values differently.
function mirroredComparison(operator: SyntaxKind): SyntaxKind | undefined {
  switch (operator) {
    case ts.SyntaxKind.LessThanToken:
      return ts.SyntaxKind.GreaterThanToken;
    case ts.SyntaxKind.LessThanEqualsToken:
      return ts.SyntaxKind.GreaterThanEqualsToken;
    case ts.SyntaxKind.ExclamationEqualsToken:
    case ts.SyntaxKind.ExclamationEqualsEqualsToken:
      return operator;
    default:
      return undefined;
  }
}

function drainedLength(condition: Expression): Expression | undefined {
  const test = ts.skipOuterExpressions(condition);
  if (!ts.isBinaryExpression(test)) return test;
  let measured = ts.skipOuterExpressions(test.left);
  let threshold = ts.skipOuterExpressions(test.right);
  let operator: SyntaxKind | undefined = test.operatorToken.kind;
  if (ts.isNumericLiteral(measured)) {
    [measured, threshold] = [threshold, measured];
    operator = mirroredComparison(operator);
  }
  if (!ts.isNumericLiteral(threshold)) return;
  const minimum = Number(threshold.text);
  if (
    (minimum === 0 &&
      (operator === ts.SyntaxKind.GreaterThanToken ||
        operator === ts.SyntaxKind.ExclamationEqualsEqualsToken ||
        operator === ts.SyntaxKind.ExclamationEqualsToken)) ||
    (minimum === 1 && operator === ts.SyntaxKind.GreaterThanEqualsToken)
  )
    return measured;
}

function shiftStatement(call: MethodCall): Statement | undefined {
  const value = outerExpression(call);
  if (ts.isExpressionStatement(value.parent)) return value.parent;
  if (ts.isVariableDeclaration(value.parent) && value.parent.initializer === value) {
    const statement = value.parent.parent.parent;
    if (ts.isVariableStatement(statement)) return statement;
  }
}

function isReadIndex(access: Expression): boolean {
  const value = outerExpression(access);
  const { parent } = value;
  if (ts.isAssignmentTarget(value) || ts.isDeleteExpression(parent)) return false;
  if (ts.isCallExpression(parent) || ts.isNewExpression(parent)) return parent.expression !== value;
  return !ts.isTaggedTemplateExpression(parent) || parent.tag !== value;
}

function keepsArrayBound(reference: Identifier, checker: CheckerAdapter): boolean {
  const { parent } = reference;
  if (ts.isVariableDeclaration(parent) && parent.name === reference) return true;
  const value = outerExpression(reference);
  const member = value.parent;
  if (ts.isElementAccessExpression(member) && member.expression === value) return isReadIndex(member);
  if (!ts.isPropertyAccessExpression(member) || member.expression !== value) return false;
  if (member.name.text === 'length') return !ts.isAssignmentTarget(outerExpression(member));
  const call = member.parent;
  return (
    member.name.text === 'shift' &&
    ts.isCallExpression(call) &&
    call.expression === member &&
    isStandardArrayCall(call, checker)
  );
}

const smallDrainBounds = new WeakMap<CheckerAdapter, WeakMap<SymbolAdapter, boolean>>();

function isSmallLocalDrain(receiver: Identifier, binding: SymbolAdapter, checker: CheckerAdapter): boolean {
  let bounds = smallDrainBounds.get(checker);
  if (!bounds) smallDrainBounds.set(checker, (bounds = new WeakMap()));
  const cached = bounds.get(binding);
  if (cached !== undefined) return cached;
  const small = proveSmallLocalDrain(receiver, binding, checker);
  bounds.set(binding, small);
  return small;
}

function proveSmallLocalDrain(receiver: Identifier, binding: SymbolAdapter, checker: CheckerAdapter): boolean {
  // The general bound analysis rejects mutations, including the shift that only shrinks this array.
  const initializer = constInitializer(receiver, checker);
  if (arraySizeBound(initializer, checker) > smallLiteralLimit) return false;
  const declaration = binding.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration)) return false;
  const statement = declaration.parent.parent;
  if (!ts.isVariableStatement(statement)) return false;
  const scope = statement.parent;
  if (!ts.isBlock(scope) && !ts.isSourceFile(scope)) return false;
  const references = referencesBySymbol(scope.getSourceFile(), receiver.text, checker).get(binding) ?? [];
  for (let index = firstReferenceInScope(references, scope); index < references.length; index++) {
    const reference = references[index];
    if (reference.end > scope.end) break;
    if (!keepsArrayBound(reference, checker)) return false;
  }
  return true;
}

function typeMembers(type: TypeAdapter): readonly TypeAdapter[] {
  return type.isUnion() ? (type.types ?? []) : [type];
}

function couldBeUnbounded(receiver: Identifier, length: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  const types = typeMembers(checker.getTypeAtLocation(receiver));
  if (!types.length || !types.every((type) => checker.isArrayType(type) || checker.isTupleType?.(type))) return false;
  if (types.some((type) => checker.isArrayType(type))) return true;
  const lengths = typeMembers(checker.getTypeAtLocation(length));
  return !lengths.length || lengths.some((type) => !type.isNumberLiteral());
}

function isWholeArraySplice(call: CallExpression, binding: SymbolAdapter, checker: CheckerAdapter): boolean {
  const method = call.expression;
  return (
    !ts.isOptionalChain(call) &&
    ts.isPropertyAccessExpression(method) &&
    method.name.text === 'splice' &&
    call.arguments.length === 1 &&
    literalInteger(call.arguments[0]) === 0 &&
    checker.getSymbolAtLocation(ts.skipOuterExpressions(method.expression)) === binding &&
    isStandardArrayCall(call, checker)
  );
}

function clearsArray(statement: Statement, binding: SymbolAdapter, checker: CheckerAdapter): boolean {
  if (!ts.isExpressionStatement(statement)) return false;
  const assignment = ts.skipOuterExpressions(statement.expression);
  if (ts.isCallExpression(assignment)) return isWholeArraySplice(assignment, binding, checker);
  if (!ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
  const left = ts.skipOuterExpressions(assignment.left);
  const right = ts.skipOuterExpressions(assignment.right);
  if (ts.isIdentifier(left)) {
    return (
      checker.getSymbolAtLocation(left) === binding && ts.isArrayLiteralExpression(right) && !right.elements.length
    );
  }
  return (
    ts.isPropertyAccessExpression(left) &&
    left.name.text === 'length' &&
    ts.isNumericLiteral(right) &&
    Number(right.text) === 0 &&
    checker.getSymbolAtLocation(ts.skipOuterExpressions(left.expression)) === binding
  );
}

interface DrainBody {
  statements: readonly Statement[];
  positions: ReadonlyMap<Statement, number>;
  hasExit: boolean;
  lastControl: number;
}

const drainBodies = new WeakMap<WhileStatement, DrainBody>();

function drainBody(owner: WhileStatement): DrainBody {
  const cached = drainBodies.get(owner);
  if (cached) return cached;
  const statements = ts.isBlock(owner.statement) ? owner.statement.statements : [owner.statement];
  const positions = new Map<Statement, number>();
  let hasExit = false;
  let lastControl = -1;
  for (const [index, statement] of statements.entries()) {
    positions.set(statement, index);
    if (ts.isExpressionStatement(statement) || ts.isVariableStatement(statement)) continue;
    lastControl = index;
    hasExit ||= ts.isBreakStatement(statement) || ts.isReturnStatement(statement) || ts.isThrowStatement(statement);
  }
  const body = { statements, positions, hasExit, lastControl };
  drainBodies.set(owner, body);
  return body;
}

function hasTerminalClear(
  body: DrainBody,
  shiftIndex: number,
  binding: SymbolAdapter,
  checker: CheckerAdapter,
): boolean {
  // Straight-line expressions and declarations cannot continue this loop before the final clear.
  const last = body.statements.length - 1;
  return shiftIndex < last && body.lastControl <= shiftIndex && clearsArray(body.statements[last], binding, checker);
}

function hasAdjacentLeadingClear(
  body: readonly Statement[],
  shiftIndex: number,
  binding: SymbolAdapter,
  checker: CheckerAdapter,
): boolean {
  if (shiftIndex === 0) return false;
  const shift = body[shiftIndex];
  // An earlier initializer in the same declaration can refill the array before the shift.
  if (ts.isVariableStatement(shift) && shift.declarationList.declarations.length !== 1) return false;
  return clearsArray(body[shiftIndex - 1], binding, checker);
}

function literalInteger(expression: Expression | undefined): number | undefined {
  if (!expression) return;
  const value = ts.skipOuterExpressions(expression);
  if (!ts.isNumericLiteral(value)) return;
  const number = Number(value.text);
  return Number.isSafeInteger(number) ? number : undefined;
}

const counterPredecessors = new WeakMap<Block | SourceFile, ReadonlyMap<WhileStatement, VariableStatement>>();

function adjacentCounterDeclarations(scope: Block | SourceFile): ReadonlyMap<WhileStatement, VariableStatement> {
  const cached = counterPredecessors.get(scope);
  if (cached) return cached;
  const declarations = new Map<WhileStatement, VariableStatement>();
  let previous: Statement | undefined;
  for (const statement of scope.statements) {
    if (previous && ts.isVariableStatement(previous) && ts.isWhileStatement(statement))
      declarations.set(statement, previous);
    previous = statement;
  }
  counterPredecessors.set(scope, declarations);
  return declarations;
}

type DrainReferencesByName = Map<string, ReadonlyMap<SymbolAdapter, readonly Identifier[]>>;
const drainReferences = new WeakMap<CheckerAdapter, WeakMap<SourceFile, DrainReferencesByName>>();

function referencesBySymbol(source: SourceFile, name: string, checker: CheckerAdapter) {
  let bySource = drainReferences.get(checker);
  if (!bySource) drainReferences.set(checker, (bySource = new WeakMap()));
  let byName = bySource.get(source);
  if (!byName) bySource.set(source, (byName = new Map()));
  const cached = byName.get(name);
  if (cached) return cached;

  // Resolve each requested name once, including same-name identifiers in nested scopes.
  const bySymbol = new Map<SymbolAdapter, Identifier[]>();
  for (const identifier of identifiersByName(source).get(name) ?? []) {
    const symbol = valueSymbol(identifier, checker);
    if (!symbol) continue;
    const references = bySymbol.get(symbol);
    if (references) references.push(identifier);
    else bySymbol.set(symbol, [identifier]);
  }
  byName.set(name, bySymbol);
  return bySymbol;
}

function firstReferenceInScope(references: readonly Identifier[], scope: Block | SourceFile): number {
  // The syntax walk records references in source order, including those outside this scope.
  let start = 0;
  let end = references.length;
  while (start < end) {
    const middle = Math.floor((start + end) / 2);
    if (references[middle].pos < scope.pos) start = middle + 1;
    else end = middle;
  }
  return start;
}

function hasAdditionalCounterReference(references: readonly Identifier[], scope: Block | SourceFile): boolean {
  if (references.length <= 2) return false;
  const third = references[firstReferenceInScope(references, scope) + 2];
  return third !== undefined && third.end <= scope.end;
}

function counterStart(operand: Identifier, owner: WhileStatement, checker: CheckerAdapter): number | undefined {
  const scope = owner.parent;
  if (!ts.isBlock(scope) && !ts.isSourceFile(scope)) return;
  const previous = adjacentCounterDeclarations(scope).get(owner);
  if (!previous || previous.declarationList.declarations.length !== 1) return;
  const [declaration] = previous.declarationList.declarations;
  if (!ts.isIdentifier(declaration.name)) return;
  const binding = checker.getSymbolAtLocation(declaration.name);
  if (!binding || checker.getSymbolAtLocation(operand) !== binding) return;
  const start = literalInteger(declaration.initializer);
  if (start === undefined) return;
  const references = referencesBySymbol(scope.getSourceFile(), operand.text, checker).get(binding) ?? [];
  if (!hasAdditionalCounterReference(references, scope)) return start;
}

function breakCondition(statement: Statement): Expression | undefined {
  if (!ts.isIfStatement(statement) || statement.elseStatement) return;
  const branch = statement.thenStatement;
  const body = ts.isBlock(branch) ? branch.statements : [branch];
  const [exit] = body;
  if (body.length === 1 && ts.isBreakStatement(exit) && !exit.label)
    return ts.skipOuterExpressions(statement.expression);
}

// Limit the proof to an adjacent counter guard whose counter is initialized immediately before this loop.
function breaksWithinCount(
  statement: Statement,
  owner: WhileStatement,
  checker: CheckerAdapter,
  iterationLimit: number,
): boolean {
  const condition = breakCondition(statement);
  if (!condition || !ts.isBinaryExpression(condition)) return false;
  const increment = ts.skipOuterExpressions(condition.left);
  if (
    (!ts.isPrefixUnaryExpression(increment) && !ts.isPostfixUnaryExpression(increment)) ||
    increment.operator !== ts.SyntaxKind.PlusPlusToken ||
    !ts.isIdentifier(increment.operand)
  )
    return false;
  const threshold = literalInteger(condition.right);
  const start = counterStart(increment.operand, owner, checker);
  if (threshold === undefined || start === undefined) return false;
  const first = start + (ts.isPrefixUnaryExpression(increment) ? 1 : 0);
  switch (condition.operatorToken.kind) {
    case ts.SyntaxKind.GreaterThanToken:
      return Math.max(1, threshold - first + 2) <= iterationLimit;
    case ts.SyntaxKind.GreaterThanEqualsToken:
      return Math.max(1, threshold - first + 1) <= iterationLimit;
    case ts.SyntaxKind.EqualsEqualsEqualsToken:
      return threshold >= first && threshold - first + 1 <= iterationLimit;
    default:
      return false;
  }
}

function hasSmallCounterGuard(
  body: readonly Statement[],
  shiftIndex: number,
  owner: WhileStatement,
  checker: CheckerAdapter,
): boolean {
  const before = body[shiftIndex - 1];
  const after = body[shiftIndex + 1];
  // A leading guard exits before the shift on its final iteration.
  if (before && breaksWithinCount(before, owner, checker, smallLiteralLimit + 1)) return true;
  return !!after && breaksWithinCount(after, owner, checker, smallLiteralLimit);
}

function checkArrayDrain(call: MethodCall, { checker, report }: PerformanceRuleContext): void {
  if (call.arguments.length || !isStandardArrayCall(call, checker)) return;
  const owner = findRepeatOwner(call, checker);
  if (!owner || !ts.isWhileStatement(owner)) return;
  const statement = shiftStatement(call);
  if (!statement) return;
  const body = drainBody(owner);
  const shiftIndex = body.positions.get(statement);
  if (shiftIndex === undefined || body.hasExit) return;
  const receiver = ts.skipOuterExpressions(call.expression.expression);
  const length = drainedLength(owner.expression);
  if (!ts.isIdentifier(receiver) || !length || !ts.isPropertyAccessExpression(length) || length.name.text !== 'length')
    return;
  const conditionReceiver = ts.skipOuterExpressions(length.expression);
  const array = checker.getSymbolAtLocation(receiver);
  if (
    !ts.isIdentifier(conditionReceiver) ||
    !array ||
    array !== checker.getSymbolAtLocation(conditionReceiver) ||
    !couldBeUnbounded(receiver, length, checker) ||
    arraySizeBound(receiver, checker, 0, true) <= smallLiteralLimit ||
    isSmallLocalDrain(receiver, array, checker) ||
    hasTerminalClear(body, shiftIndex, array, checker) ||
    hasAdjacentLeadingClear(body.statements, shiftIndex, array, checker) ||
    hasSmallCounterGuard(body.statements, shiftIndex, owner, checker)
  )
    return;
  report(
    call.expression.name,
    'array-shift-in-fifo-drain',
    'Removing the first item repeatedly can move the remaining indexed elements on every iteration.',
    'Measure with realistic queue sizes. An alternate queue or head index changes when items are removed and released.',
  );
}

export { checkArrayDrain };
