import { ts } from '../../shared/analysis/compiler.js';
import { standardInterface } from '../collections/repeated.js';
import {
  constInitializer,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { isAsyncFunction } from '../../shared/analysis/ast-helpers.js';
import {
  bindingIdentifiers,
  conditionalAssignments,
  constSource,
  enclosingLoop,
  freshSelectedProperty,
  isGlobalMethodCall,
  MAX_SOURCE_DEPTH,
  valueSymbol,
} from './phase5-ast.js';
import { isSeedSource, SEED_REASON } from '../analysis/review-context.js';
import { consoleDiagnosticCall, enclosingText, isPerItemOutput } from './json-stringify-output.js';
import type { CallExpression, Expression, Identifier, Node } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';

// The names that take a new value on each pass: the item and index parameters of an array callback
// (not a reduce accumulator or the array itself) and the variables a `for` statement declares.
function iterationBindings(loop: Node): Identifier[] {
  if (ts.isCallExpression(loop)) {
    const callback = loop.arguments[0];
    if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return [];
    const first = ts.isPropertyAccessExpression(loop.expression) && loop.expression.name.text === 'reduce' ? 1 : 0;
    return callback.parameters.slice(first, first + 2).flatMap((parameter) => bindingIdentifiers(parameter.name, []));
  }
  const initializer =
    ts.isForStatement(loop) || ts.isForOfStatement(loop) || ts.isForInStatement(loop) ? loop.initializer : undefined;
  if (!initializer) return [];
  if (ts.isIdentifier(initializer) && (ts.isForOfStatement(loop) || ts.isForInStatement(loop))) return [initializer];
  if (!ts.isVariableDeclarationList(initializer)) return [];
  if (ts.isForStatement(loop) && (initializer.flags & ts.NodeFlags.BlockScoped) === ts.NodeFlags.Const) return [];
  return initializer.declarations.flatMap((declaration) => bindingIdentifiers(declaration.name, []));
}

const maxStreamFrameDepth = 12;

function isLiteralScalar(expression: Expression): boolean {
  return (
    ts.isStringLiteralLike(expression) ||
    ts.isNumericLiteral(expression) ||
    expression.kind === ts.SyntaxKind.TrueKeyword ||
    expression.kind === ts.SyntaxKind.FalseKeyword ||
    expression.kind === ts.SyntaxKind.NullKeyword
  );
}

const maxCheapFallbackTextLength = 64;

function isCheapFallback(value: Expression): boolean {
  const fallback = unwrapExpression(value);
  if (ts.isStringLiteralLike(fallback)) return fallback.text.length <= maxCheapFallbackTextLength;
  return (
    isLiteralScalar(fallback) ||
    (ts.isObjectLiteralExpression(fallback) && fallback.properties.length === 0) ||
    (ts.isArrayLiteralExpression(fallback) && fallback.elements.length === 0)
  );
}

const maxStringProjectionPrefixLength = 256;
// A positive class of literal delimiters leaves other characters available to distinguish items.
const delimiterClassLiteral = /^\/\[[<>{}(),:;!?]+\]\/g$/;

function strippedStringReceiver(value: Expression, checker: CheckerAdapter): Expression | undefined {
  const call = unwrapExpression(value);
  if (!ts.isCallExpression(call) || call.questionDotToken || call.arguments.length !== 2) return;
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee) || callee.questionDotToken || callee.name.text !== 'replace') return;
  const [pattern, replacement] = call.arguments;
  if (
    !ts.isRegularExpressionLiteral(pattern) ||
    !delimiterClassLiteral.test(pattern.text) ||
    !ts.isStringLiteralLike(replacement) ||
    replacement.text !== ''
  )
    return;
  const source = unwrapExpression(callee.expression);
  if (!(checker.getTypeAtLocation(source).flags & ts.TypeFlags.String)) return;
  if (standardInterface(call, checker) === 'String') return source;
}

function boundedStringPrefixReceiver(call: CallExpression, checker: CheckerAdapter): Expression | undefined {
  const callee = call.expression;
  if (
    !ts.isPropertyAccessExpression(callee) ||
    callee.questionDotToken ||
    callee.name.text !== 'slice' ||
    call.questionDotToken ||
    call.arguments.length !== 2
  )
    return;
  const start = unwrapExpression(call.arguments[0]);
  const end = unwrapExpression(call.arguments[1]);
  if (!ts.isNumericLiteral(start) || Number(start.text) !== 0) return;
  const limit = ts.isIdentifier(end) ? constInitializer(end, checker) : end;
  if (!limit || !ts.isNumericLiteral(limit)) return;
  const length = Number(limit.text);
  if (!Number.isSafeInteger(length) || length <= 0 || length > maxStringProjectionPrefixLength) return;
  const source = strippedStringReceiver(callee.expression, checker);
  if (source && standardInterface(call, checker) === 'String') return source;
}

// Broader output cases admit fresh records. Stream frames can also contain literal arrays and text.
function isDirectIterationValue(value: Expression, loop: Node, checker: CheckerAdapter, frameDepth?: number): boolean {
  if (frameDepth !== undefined && frameDepth > maxStreamFrameDepth) return false;
  const nextDepth = frameDepth === undefined ? undefined : frameDepth + 1;
  function directFields(fields: readonly (Expression | undefined)[]): boolean {
    let hasItemField = false;
    const plainFields = fields.every((field) => {
      if (!field) return false;
      const expression = unwrapExpression(field);
      if (isLiteralScalar(expression)) return true;
      if (!isDirectIterationValue(expression, loop, checker, nextDepth)) return false;
      hasItemField = true;
      return true;
    });
    return plainFields && hasItemField;
  }
  const expression = unwrapExpression(value);
  if (ts.isConditionalExpression(expression))
    return (
      isDirectIterationValue(expression.whenTrue, loop, checker, nextDepth) &&
      isDirectIterationValue(expression.whenFalse, loop, checker, nextDepth)
    );
  if (ts.isObjectLiteralExpression(expression)) {
    const names = expression.properties.map((property) => staticPropertyName(property.name));
    if (
      names.includes(undefined) ||
      names.includes('toJSON') ||
      names.includes('__proto__') ||
      new Set(names).size !== names.length
    )
      return false;
    return directFields(
      expression.properties.map((property) =>
        ts.isPropertyAssignment(property)
          ? property.initializer
          : ts.isShorthandPropertyAssignment(property)
            ? property.name
            : undefined,
      ),
    );
  }
  if (frameDepth !== undefined) {
    if (ts.isArrayLiteralExpression(expression)) return directFields(expression.elements);
    if (ts.isTemplateExpression(expression))
      return directFields(expression.templateSpans.map((span) => span.expression));
    if (
      ts.isCallExpression(expression) &&
      expression.arguments.length === 1 &&
      isGlobalMethodCall(expression, 'JSON', 'stringify', checker)
    )
      return isDirectIterationValue(expression.arguments[0], loop, checker, nextDepth);
  }
  let binding = expression;
  while (ts.isPropertyAccessExpression(binding) || ts.isElementAccessExpression(binding)) {
    if (staticMemberName(binding) === undefined) return false;
    binding = unwrapExpression(binding.expression);
  }
  if (!ts.isIdentifier(binding)) return false;
  const symbol = valueSymbol(binding, checker);
  return !!symbol && iterationBindings(loop).some((item) => valueSymbol(item, checker) === symbol);
}

function dependsOnIteration(
  value: Expression,
  serialize: CallExpression,
  loop: Node,
  checker: CheckerAdapter,
): boolean {
  const symbols = new Set(iterationBindings(loop).map((name) => checker.getSymbolAtLocation(name)));
  symbols.delete(undefined);
  if (symbols.size === 0) return false;
  function resolvesToIteration(
    expression: Expression,
    depth = 0,
    allowObjectLiteral = false,
    allowCall = true,
    path: 'value' | 'call-input' = 'value',
  ): boolean {
    const origin = unwrapExpression(expression);
    if (ts.isConditionalExpression(origin))
      return (
        resolvesToIteration(origin.whenTrue, depth, allowObjectLiteral, false, path) &&
        resolvesToIteration(origin.whenFalse, depth, allowObjectLiteral, false, path)
      );
    if (
      ts.isBinaryExpression(origin) &&
      (origin.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
        origin.operatorToken.kind === ts.SyntaxKind.BarBarToken)
    )
      return path === 'value' && isCheapFallback(origin.right) && resolvesToIteration(origin.left, depth, false, false);
    if (ts.isAwaitExpression(origin))
      return resolvesToIteration(origin.expression, depth, allowObjectLiteral, allowCall, path);
    if (ts.isPropertyAccessExpression(origin))
      return resolvesToIteration(origin.expression, depth, false, allowCall, path);
    if (ts.isElementAccessExpression(origin))
      return (
        resolvesToIteration(origin.expression, depth, false, allowCall, path) ||
        resolvesToIteration(origin.argumentExpression, depth, false, allowCall, path)
      );
    if (ts.isCallExpression(origin)) {
      const source = path === 'value' && boundedStringPrefixReceiver(origin, checker);
      if (source && resolvesToIteration(source, depth, false, false)) return true;
      // Keep direct argument evidence. A varying receiver or a fallback argument can still yield a shared result.
      return (
        allowCall &&
        origin.arguments.some((argument) => resolvesToIteration(argument, depth, false, true, 'call-input'))
      );
    }
    if (allowObjectLiteral && ts.isObjectLiteralExpression(origin)) {
      const names = origin.properties.map((property) => staticPropertyName(property.name));
      if (names.includes(undefined) || new Set(names).size !== names.length) return false;
      return origin.properties.some((property) => {
        if (ts.isPropertyAssignment(property))
          return resolvesToIteration(property.initializer, depth, true, allowCall, path);
        return (
          ts.isShorthandPropertyAssignment(property) && resolvesToIteration(property.name, depth, true, allowCall, path)
        );
      });
    }
    if (!ts.isIdentifier(origin)) return false;
    const symbol = valueSymbol(origin, checker);
    if (symbols.has(symbol)) return true;
    const isDestructured = !!symbol?.valueDeclaration && ts.isBindingElement(symbol.valueDeclaration);
    const source = depth < MAX_SOURCE_DEPTH ? constSource(origin, checker) : undefined;
    if (!source || (isDestructured && ts.isConditionalExpression(source))) return false;
    return resolvesToIteration(source, depth + 1, allowObjectLiteral && !isDestructured, allowCall, path);
  }

  // Whole-object output can depend on any field. A selected member cannot inherit proof from siblings.
  const selected = freshSelectedProperty(value, serialize, checker);
  if (selected && resolvesToIteration(selected, 0, true)) return true;
  const binding = unwrapExpression(value);
  if (ts.isIdentifier(binding)) {
    const declaration = valueSymbol(binding, checker)?.valueDeclaration;
    const initializer = declaration && ts.isVariableDeclaration(declaration) && constSource(binding, checker);
    // Resolve this one local choice before walking aliases in each arm. Nested choices do not reset the limit.
    if (initializer && ts.isConditionalExpression(initializer)) return resolvesToIteration(initializer, 0, true);
  }
  if (resolvesToIteration(value, 0, true)) return true;
  if (ts.isIdentifier(binding)) {
    const alternatives = conditionalAssignments(binding, loop, checker);
    return alternatives.length > 0 && alternatives.every((branch) => resolvesToIteration(branch, 0, true, false));
  }
  return false;
}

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

function checkJsonStringifyInLoop(call: CallExpression, context: PerformanceRuleContext, cliReason?: string): void {
  if (!isGlobalMethodCall(call, 'JSON', 'stringify', context.checker)) return;
  let loop = enclosingLoop(call);
  while (loop && runsOncePerLoop(call, loop)) loop = enclosingLoop(loop);
  if (!loop || isEscapingThrow(call, loop) || diagnosticPrecedesEscapingThrow(call, loop, context.checker)) return;
  const [value] = call.arguments;
  if (value && isStreamedItemFrame(call, value, loop, context.checker)) return;
  if (
    value &&
    (isPerItemOutput(call, loop, context.checker, () => isDirectIterationValue(value, loop, context.checker)) ||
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
  context.report(
    call,
    'json-stringify-in-loop',
    'JSON.stringify runs inside a loop; serialize once outside the loop or stream the output.',
    cliReason ?? (isSeedSource(call.getSourceFile().fileName) ? SEED_REASON : undefined),
  );
}

export { checkJsonStringifyInLoop };
