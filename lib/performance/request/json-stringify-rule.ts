import { ts } from '../../shared/analysis/compiler.js';
import { standardInterface } from '../collections/repeated.js';
import {
  constInitializer,
  outermostExpression,
  referencesOf,
  staticMemberName,
  staticNullish,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { isAsyncFunction } from '../../shared/analysis/ast-helpers.js';
import {
  containsMatchingNode,
  enclosingLoop,
  isGlobalMethodCall,
  MAX_SOURCE_DEPTH,
  valueSymbol,
} from './phase5-ast.js';
import {
  dependsOnIteration,
  isCheapFallback,
  isDirectIterationValue,
  isLiteralScalar,
} from './json-stringify-iteration.js';
import { isSeedSource, relativeToProject, SEED_REASON } from '../analysis/review-context.js';
import { consoleDiagnosticCall, enclosingText, isPerItemOutput } from './json-stringify-output.js';
import type { CallExpression, Expression, Identifier, Node } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';

const maxSortedTupleFields = 8;
const untypedFlags = ts.TypeFlags.Any | ts.TypeFlags.Unknown;
const jsonScalarFlags =
  ts.TypeFlags.StringLike |
  ts.TypeFlags.NumberLike |
  ts.TypeFlags.BooleanLike |
  ts.TypeFlags.Null |
  ts.TypeFlags.Undefined;

function isJsonScalar(type: TypeAdapter): boolean {
  if (type.isUnion()) return !!type.types?.length && type.types.every(isJsonScalar);
  return (type.flags & jsonScalarFlags) !== 0;
}

function returnsSortedMapItem(call: CallExpression, loop: CallExpression): boolean {
  const callback = loop.arguments[0];
  if (!callback || !ts.isArrowFunction(callback) || unwrapExpression(callback.body) !== call) return false;
  const sort = loop.parent;
  return (
    ts.isPropertyAccessExpression(sort) &&
    sort.expression === loop &&
    sort.name.text === 'sort' &&
    ts.isCallExpression(sort.parent) &&
    sort.parent.expression === sort &&
    sort.parent.arguments.length === 0
  );
}

function isOuterParameter(receiver: Identifier, loop: Node, checker: CheckerAdapter): boolean {
  const declaration = valueSymbol(receiver, checker)?.valueDeclaration;
  const parameter =
    declaration && ts.isBindingElement(declaration) && ts.isObjectBindingPattern(declaration.parent)
      ? declaration.parent.parent
      : declaration;
  return !!parameter && ts.isParameter(parameter) && parameter.pos < loop.pos;
}

// An untyped map can support contextual advice. Other unsupported calls keep the ordinary warning.
function sortedMapUsesStandardArray(call: CallExpression, loop: Node, checker: CheckerAdapter): boolean | undefined {
  if (
    !ts.isCallExpression(loop) ||
    !ts.isPropertyAccessExpression(loop.expression) ||
    loop.expression.name.text !== 'map'
  )
    return;
  if (!returnsSortedMapItem(call, loop)) return;
  const owner = standardInterface(loop, checker);
  if (owner === 'Array' || owner === 'ReadonlyArray') return true;
  if (!owner && checker.getTypeAtLocation(loop.expression.expression).flags & untypedFlags) return false;
}

// Fixed tuples returned from a sorted map commonly encode each item's identity.
function sortedTupleOutput(call: CallExpression, value: Expression, loop: Node, checker: CheckerAdapter) {
  const tuple = unwrapExpression(value);
  if (
    !ts.isArrayLiteralExpression(tuple) ||
    tuple.elements.length > maxSortedTupleFields ||
    call.arguments.length !== 1
  )
    return;
  const standardArray = sortedMapUsesStandardArray(call, loop, checker);
  if (standardArray === undefined) return;
  let itemFields = 0;
  let outerFields = 0;
  let needsReview = !standardArray;
  for (const component of tuple.elements) {
    const expression = unwrapExpression(component);
    const field =
      ts.isBinaryExpression(expression) &&
      expression.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken &&
      expression.right.kind === ts.SyntaxKind.NullKeyword
        ? unwrapExpression(expression.left)
        : expression;
    if (isLiteralScalar(field)) continue;
    if (!ts.isPropertyAccessExpression(field) || !ts.isIdentifier(field.expression)) return;
    const itemField = isDirectIterationValue(field, loop, checker);
    if (itemField) itemFields++;
    const type = checker.getTypeAtLocation(field);
    if (!isJsonScalar(type)) {
      if (!(type.flags & untypedFlags)) return;
      needsReview = true;
    }
    if (itemField) continue;
    if (!isOuterParameter(field.expression, loop, checker) || ++outerFields > 1) return;
    needsReview = true;
  }
  if (itemFields) return needsReview ? 'contextual' : 'scalar';
}

function isStreamedItemFrame(call: CallExpression, value: Expression, loop: Node, checker: CheckerAdapter): boolean {
  if (!ts.isForOfStatement(loop) || !loop.awaitModifier || call.arguments.length !== 1) return false;
  const frame = enclosingText(call);
  const write = frame.parent;
  if (
    !ts.isTemplateExpression(frame) ||
    frame.head.text !== 'data: ' ||
    frame.templateSpans.length !== 1 ||
    frame.templateSpans[0].literal.text !== '\n\n' ||
    !ts.isCallExpression(write) ||
    write.arguments[0] !== frame ||
    !ts.isPropertyAccessExpression(write.expression) ||
    write.expression.name.text !== 'write'
  )
    return false;
  return isDirectIterationValue(value, loop, checker, 0);
}

// A `for` initializer and a `for...of` iterable are evaluated once, before the first pass.
function runsOncePerLoop(node: Node, loop: Node): boolean {
  const setup = ts.isForStatement(loop) ? loop.initializer : ts.isForOfStatement(loop) ? loop.expression : undefined;
  return setup !== undefined && node.pos >= setup.pos && node.end <= setup.end;
}

function isEscapingThrow(node: Node, loop: Node): boolean {
  // A throw ends a synchronous array callback's whole iteration; an async callback only rejects that item.
  if (ts.isCallExpression(loop) && isAsyncFunction(loop.arguments[0])) return false;
  const statement = ts.findAncestor(node, (ancestor) => ts.isThrowStatement(ancestor) || ts.isFunctionLike(ancestor));
  if (!statement || !ts.isThrowStatement(statement)) return false;
  for (let child: Node = statement; child.parent && !ts.isFunctionLike(child); child = child.parent) {
    const parent = child.parent;
    if (!ts.isTryStatement(parent)) continue;
    if ((parent.tryBlock === child && parent.catchClause) || (parent.finallyBlock && parent.finallyBlock !== child))
      return false;
  }
  return true;
}

// In `for (let attempt = 0; attempt <= max; attempt++)`, code after `if (attempt < max) { ...; continue; }`
// runs only on the last attempt, so it executes once however many retries happen.
function runsOnlyOnFinalAttempt(call: Node, loop: Node, checker: CheckerAdapter): boolean {
  if (!ts.isForStatement(loop) || !loop.condition) return false;
  const condition = unwrapExpression(loop.condition);
  if (
    !ts.isBinaryExpression(condition) ||
    condition.operatorToken.kind !== ts.SyntaxKind.LessThanEqualsToken ||
    !ts.isIdentifier(condition.left)
  )
    return false;
  const limit = unwrapExpression(condition.right);
  if (!ts.isNumericLiteral(limit) && !(ts.isIdentifier(limit) && constInitializer(limit, checker))) return false;
  const counter = condition.left;
  const rewritten = referencesOf(counter, loop.statement, checker).some((reference) =>
    ts.isAssignmentTarget(outermostExpression(reference)),
  );
  if (rewritten) return false;
  const isRetryGuard = (statement: Node): boolean => {
    if (!ts.isIfStatement(statement) || statement.elseStatement) return false;
    const test = unwrapExpression(statement.expression);
    if (
      !ts.isBinaryExpression(test) ||
      test.operatorToken.kind !== ts.SyntaxKind.LessThanToken ||
      !ts.isIdentifier(test.left) ||
      valueSymbol(test.left, checker) !== valueSymbol(counter, checker) ||
      test.right.getText() !== condition.right.getText()
    )
      return false;
    const taken = ts.isBlock(statement.thenStatement)
      ? statement.thenStatement.statements.at(-1)
      : statement.thenStatement;
    return !!taken && ts.isContinueStatement(taken) && !taken.label;
  };
  for (let child: Node = call; child.parent && child !== loop; child = child.parent) {
    if (ts.isFunctionLike(child.parent)) return false;
    const parent = child.parent;
    if (!ts.isBlock(parent)) continue;
    const index = parent.statements.findIndex((statement) => statement === child);
    if (index > 0 && parent.statements.slice(0, index).some(isRetryGuard)) return true;
  }
  return false;
}

function continuesLoop(node: Node): boolean {
  if (ts.isContinueStatement(node)) return true;
  if (ts.isFunctionLike(node)) return false;
  return ts.forEachChild(node, (child) => (continuesLoop(child) ? true : undefined)) ?? false;
}

// A catch block that always returns or throws ends the loop, so its work happens once.
function inLoopEndingCatch(call: Node, loop: Node): boolean {
  if (ts.isCallExpression(loop)) return false;
  const clause = ts.findAncestor(call, (node) => node === loop || ts.isFunctionLike(node) || ts.isCatchClause(node));
  if (!clause || !ts.isCatchClause(clause)) return false;
  const last = clause.block.statements.at(-1);
  return !!last && (ts.isReturnStatement(last) || ts.isThrowStatement(last)) && !continuesLoop(clause.block);
}

const maxTinyLiteralNodes = 8;

// A fixed literal of a few scalars costs almost nothing to serialize, even though it could be hoisted.
function isTinyConstantLiteral(value: Expression): boolean {
  let nodes = 0;
  function constant(expression: Expression): boolean {
    const literal = unwrapExpression(expression);
    if (++nodes > maxTinyLiteralNodes) return false;
    if (isLiteralScalar(literal)) return true;
    if (ts.isArrayLiteralExpression(literal)) return literal.elements.every(constant);
    return (
      ts.isObjectLiteralExpression(literal) &&
      literal.properties.every(
        (property) =>
          ts.isPropertyAssignment(property) &&
          staticPropertyName(property.name) !== undefined &&
          constant(property.initializer),
      )
    );
  }
  const literal = unwrapExpression(value);
  return (ts.isArrayLiteralExpression(literal) || ts.isObjectLiteralExpression(literal)) && constant(literal);
}

function diagnosticPrecedesEscapingThrow(call: CallExpression, loop: Node, checker: CheckerAdapter): boolean {
  const statement = consoleDiagnosticCall(call, checker)?.parent;
  if (!statement || !ts.isExpressionStatement(statement) || !ts.isBlock(statement.parent)) return false;
  const siblings = statement.parent.statements;
  const next = siblings[siblings.indexOf(statement) + 1];
  return next !== undefined && ts.isThrowStatement(next) && isEscapingThrow(next, loop);
}

function isJsonEquality(call: CallExpression): boolean {
  const parent = enclosingText(call).parent;
  return (
    ts.isBinaryExpression(parent) &&
    [
      ts.SyntaxKind.EqualsEqualsEqualsToken,
      ts.SyntaxKind.ExclamationEqualsEqualsToken,
      ts.SyntaxKind.EqualsEqualsToken,
      ts.SyntaxKind.ExclamationEqualsToken,
    ].includes(parent.operatorToken.kind)
  );
}

// An update can serialize a fresh row-local accumulator whose mutations defeat
// immutable alias tracing. Keep shared values and constants at default priority.
function migrationRecord(call: CallExpression, value: Expression, loop: Node, checker: CheckerAdapter): boolean {
  if (call.arguments.length !== 1 || !ts.isPropertyAssignment(call.parent) || !ts.isIdentifier(value)) return false;
  const binding = valueSymbol(value, checker)?.valueDeclaration;
  if (!binding || !ts.isVariableDeclaration(binding) || !ts.findAncestor(binding, (node) => node === loop))
    return false;
  if (!/(?:^|[/\\])migrations?[/\\]/i.test(relativeToProject(call.getSourceFile().fileName, true))) return false;
  const body = ts.isCallExpression(loop) ? loop.arguments[0] : loop;
  const readsRow = (input: Node) =>
    containsMatchingNode(input, (node) => ts.isIdentifier(node) && dependsOnIteration(node, call, loop, checker));
  const assignedFromRow = (target: Identifier) => {
    const symbol = valueSymbol(target, checker);
    if (!symbol) return false;
    let assigned = false;
    const unrelated = containsMatchingNode(body, (node) => {
      if (
        node.end > call.pos ||
        !ts.isBinaryExpression(node) ||
        node.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
        !ts.isIdentifier(node.left) ||
        valueSymbol(node.left, checker) !== symbol
      )
        return false;
      if (isCheapFallback(node.right)) return false;
      assigned = true;
      return !readsRow(node.right);
    });
    return assigned && !unrelated;
  };
  const source = binding.initializer;
  if (!source) return assignedFromRow(value);
  if (
    ts.isCallExpression(source) &&
    ts.isPropertyAccessExpression(source.expression) &&
    source.expression.name.text === 'reduce'
  ) {
    const input = source.expression.expression;
    return (
      ts.isCallExpression(input) &&
      isGlobalMethodCall(input, 'Object', 'keys', checker) &&
      input.arguments.length === 1 &&
      ts.isIdentifier(input.arguments[0]) &&
      assignedFromRow(input.arguments[0])
    );
  }
  if (!ts.isArrayLiteralExpression(source) || source.elements.length) return false;
  return containsMatchingNode(body, (node) => {
    if (
      node.end > call.pos ||
      !ts.isCallExpression(node) ||
      !ts.isPropertyAccessExpression(node.expression) ||
      node.expression.name.text !== 'push' ||
      !ts.isIdentifier(node.expression.expression) ||
      valueSymbol(node.expression.expression, checker)?.valueDeclaration !== binding
    )
      return false;
    if (node.arguments.some(readsRow)) return true;
    const inner = enclosingLoop(node);
    return (
      !!inner &&
      inner !== loop &&
      ts.isForOfStatement(inner) &&
      dependsOnIteration(inner.expression, call, loop, checker, 'migration')
    );
  });
}

function encodesField(call: CallExpression, value: Expression, loop: Node, checker: CheckerAdapter): boolean {
  const assignment = call.parent;
  if (
    !ts.isBinaryExpression(assignment) ||
    assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
    assignment.right !== call
  )
    return false;
  if (
    ts.isElementAccessExpression(assignment.left) &&
    isDirectIterationValue(assignment.left.argumentExpression, loop, checker) &&
    dependsOnIteration(value, call, loop, checker, 'context')
  )
    return true;
  if (!ts.isIdentifier(value)) return false;
  const declaration = valueSymbol(value, checker)?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !declaration.initializer ||
    !ts.findAncestor(declaration, (node) => node === loop)
  )
    return false;
  // The assignment receiving the serialized text happens after its argument is evaluated.
  if (
    referencesOf(value, loop, checker).some(
      (reference) =>
        reference.pos >= declaration.end &&
        reference.end <= assignment.pos &&
        ts.isAssignmentTarget(outermostExpression(reference)),
    )
  )
    return false;
  const initial = unwrapExpression(declaration.initializer);
  if (ts.isIdentifier(assignment.left) && valueSymbol(assignment.left, checker) === valueSymbol(value, checker))
    return ts.isElementAccessExpression(initial) && isDirectIterationValue(initial.argumentExpression, loop, checker);
  return (
    ts.isElementAccessExpression(assignment.left) &&
    ts.isArrayLiteralExpression(initial) &&
    initial.elements.some(
      (entry) => ts.isObjectLiteralExpression(entry) && dependsOnIteration(entry, call, loop, checker),
    )
  );
}

// Hoisting the serialization would reuse the first item's data. Keep the cost
// visible for large payloads and preserve warnings for JSON cloning or a custom
// replacer, which may do substantial work even on small records.
function itemEncoding(call: CallExpression, value: Expression, loop: Node, checker: CheckerAdapter): boolean {
  const parent = call.parent;
  if (ts.isCallExpression(parent) && isGlobalMethodCall(parent, 'JSON', 'parse', checker)) return false;
  if (isDirectIterationValue(value, loop, checker) || encodesField(call, value, loop, checker)) return true;
  if (!dependsOnIteration(value, call, loop, checker)) return false;
  if (ts.isPropertyAssignment(parent) || ts.isTemplateSpan(parent) || ts.isConditionalExpression(parent)) return true;
  if (!ts.isCallExpression(parent)) return false;
  const callee = parent.expression;
  const name = ts.isIdentifier(callee) ? callee.text : staticMemberName(callee);
  return (
    !!name &&
    (/^(?:fsWriteFile|writeFile(?:Sync)?|\$executeRawUnsafe|btoa)$/.test(name) || /hash|digest|checksum/i.test(name))
  );
}

function hasJsonReplacer(argument: Expression, checker: CheckerAdapter, depth = 0): boolean {
  const value = unwrapExpression(argument);
  if (staticNullish(value, checker)) return false;
  if (!ts.isIdentifier(value) || depth >= MAX_SOURCE_DEPTH) return true;
  const initial = constInitializer(value, checker);
  return !initial || hasJsonReplacer(initial, checker, depth + 1);
}

function checkJsonStringifyInLoop(call: CallExpression, context: PerformanceRuleContext, cliReason?: string): void {
  if (!isGlobalMethodCall(call, 'JSON', 'stringify', context.checker)) return;
  let loop = enclosingLoop(call);
  while (loop && runsOncePerLoop(call, loop)) loop = enclosingLoop(loop);
  if (!loop || isEscapingThrow(call, loop) || diagnosticPrecedesEscapingThrow(call, loop, context.checker)) return;
  if (runsOnlyOnFinalAttempt(call, loop, context.checker) || inLoopEndingCatch(call, loop)) return;
  const [value, replacer] = call.arguments;
  const hasReplacer = !!replacer && hasJsonReplacer(replacer, context.checker);
  if (value && isStreamedItemFrame(call, value, loop, context.checker)) return;
  if (
    value &&
    ((!hasReplacer &&
      isPerItemOutput(call, loop, context.checker, () => isDirectIterationValue(value, loop, context.checker))) ||
      isJsonEquality(call)) &&
    dependsOnIteration(value, call, loop, context.checker)
  )
    return;
  const tuple = value && sortedTupleOutput(call, value, loop, context.checker);
  if (tuple === 'scalar') return;
  if (tuple === 'contextual') {
    context.report(
      call,
      'json-stringify-in-loop',
      'Each item is serialized into its own fixed-length tuple before sorting. Check whether its fields are small scalar values.',
      'The tuple contains item fields alongside an outer value or a value whose type could not be verified.',
    );
    return;
  }
  if (value && migrationRecord(call, value, loop, context.checker)) {
    context.report(
      call,
      'json-stringify-in-loop',
      'A migration serializes a local value into an output record. Check whether the payload varies by row before moving serialization outside the loop.',
      'The payload is assembled within a migration loop. Measure backfill cost for large tables.',
    );
    return;
  }
  if (value && !hasReplacer && itemEncoding(call, value, loop, context.checker)) {
    context.report(
      call,
      'json-stringify-in-loop',
      'The serialized value depends on the current item. For large payloads, measure encoding cost and avoid serializing the same item twice.',
      'Each iteration can produce a different JSON value. Moving serialization outside the loop may change the output.',
    );
    return;
  }
  if (value && !hasReplacer && isTinyConstantLiteral(value)) {
    context.report(
      call,
      'json-stringify-in-loop',
      'JSON.stringify serializes the same small literal on every pass. Move it into a constant outside the loop if the loop is hot.',
      'The serialized value is a fixed literal of a few scalars, so each pass costs very little.',
    );
    return;
  }
  context.report(
    call,
    'json-stringify-in-loop',
    hasReplacer
      ? 'JSON.stringify uses a replacer inside a loop. Measure the cost of applying it to each item and avoid repeating work that does not depend on the item.'
      : 'JSON.stringify runs inside a loop; serialize once outside the loop or stream the output.',
    cliReason ?? (isSeedSource(call.getSourceFile().fileName) ? SEED_REASON : undefined),
  );
}

export { checkJsonStringifyInLoop };
