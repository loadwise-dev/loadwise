import { ts } from '../../shared/analysis/compiler.js';
import { standardInterface } from '../collections/repeated.js';
import {
  constInitializer,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import {
  bindingIdentifiers,
  conditionalAssignments,
  constSource,
  freshSelectedProperty,
  isGlobalMethodCall,
  MAX_SOURCE_DEPTH,
  valueSymbol,
} from './phase5-ast.js';
import type {
  BinaryExpression,
  CallExpression,
  ConditionalExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
} from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';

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
  if (!initializer) return dequeuedBindings(loop);
  if (ts.isIdentifier(initializer) && (ts.isForOfStatement(loop) || ts.isForInStatement(loop))) return [initializer];
  if (!ts.isVariableDeclarationList(initializer)) return [];
  if (ts.isForStatement(loop) && (initializer.flags & ts.NodeFlags.BlockScoped) === ts.NodeFlags.Const) return [];
  return initializer.declarations.flatMap((declaration) => bindingIdentifiers(declaration.name, []));
}

// A `while` loop that takes its next item with `queue.shift()`, `stack.pop()`, `reader.read()` or
// `iterator.next()` gets a fresh value on each pass, like a `for...of` variable.
const dequeueMethods = new Set(['shift', 'pop', 'read', 'next']);

function dequeuedBindings(loop: Node): Identifier[] {
  if (!ts.isWhileStatement(loop) && !ts.isDoStatement(loop)) return [];
  if (!ts.isBlock(loop.statement)) return [];
  return loop.statement.statements.flatMap((statement) =>
    ts.isVariableStatement(statement)
      ? statement.declarationList.declarations.flatMap((declaration) => {
          const initializer = declaration.initializer && unwrapExpression(declaration.initializer);
          const call =
            initializer && ts.isAwaitExpression(initializer) ? unwrapExpression(initializer.expression) : initializer;
          return call &&
            ts.isCallExpression(call) &&
            ts.isPropertyAccessExpression(call.expression) &&
            dequeueMethods.has(call.expression.name.text)
            ? bindingIdentifiers(declaration.name, [])
            : [];
        })
      : [],
  );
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

// Some migrations receive a column as either JSON text or its decoded value.
// Only a parser of the same guarded field can stand in for that field here.
function decodesStringColumn(choice: ConditionalExpression, checker: CheckerAdapter): boolean {
  const condition = unwrapExpression(choice.condition);
  if (!ts.isBinaryExpression(condition) || condition.operatorToken.kind !== ts.SyntaxKind.EqualsEqualsEqualsToken)
    return false;
  if (
    !ts.isTypeOfExpression(condition.left) ||
    !ts.isStringLiteral(condition.right) ||
    condition.right.text !== 'string'
  )
    return false;
  const decoded = unwrapExpression(choice.whenTrue);
  if (!ts.isCallExpression(decoded) || decoded.arguments.length !== 1 || !ts.isIdentifier(decoded.expression))
    return false;
  if (decoded.expression.text !== 'parse' && decoded.expression.text !== 'parseJSON') return false;
  const declarations = checker.getSymbolAtLocation(decoded.expression)?.declarations;
  if (declarations?.some((declaration) => !ts.isImportSpecifier(declaration))) return false;
  const field = unwrapExpression(choice.whenFalse).getText();
  return (
    unwrapExpression(condition.left.expression).getText() === field &&
    unwrapExpression(decoded.arguments[0]).getText() === field
  );
}

type EvidenceKind = 'output' | 'context' | 'migration';
type EvidencePath = 'value' | 'call-input';

interface IterationScope {
  symbols: ReadonlySet<SymbolAdapter | undefined>;
  checker: CheckerAdapter;
  evidence: EvidenceKind;
}

interface IterationWalk {
  depth: number;
  allowObjectLiteral: boolean;
  allowCall: boolean;
  path: EvidencePath;
}

const initialWalk: IterationWalk = { depth: 0, allowObjectLiteral: false, allowCall: true, path: 'value' };

// Nested choices walk each arm in more than one mode, so without a memo the repeated walks double
// at every level. A result depends only on the expression and the walk mode within one scope.
const conditionalResults = new WeakMap<IterationScope, Map<string, boolean>>();

function resolvesConditional(scope: IterationScope, origin: ConditionalExpression, walk: IterationWalk): boolean {
  let results = conditionalResults.get(scope);
  if (!results) {
    results = new Map();
    conditionalResults.set(scope, results);
  }
  const key = `${origin.pos}:${origin.end}:${walk.depth}:${walk.allowObjectLiteral}:${walk.allowCall}:${walk.path}`;
  let result = results.get(key);
  if (result === undefined) {
    result = walkConditional(scope, origin, walk);
    results.set(key, result);
  }
  return result;
}

function walkConditional(scope: IterationScope, origin: ConditionalExpression, walk: IterationWalk): boolean {
  const trueArm = resolvesToIteration(scope, origin.whenTrue, {
    ...walk,
    allowCall: scope.evidence === 'migration' && decodesStringColumn(origin, scope.checker),
  });
  const falseArm = resolvesToIteration(scope, origin.whenFalse, { ...walk, allowCall: false });
  if (trueArm && falseArm) return true;
  // A fixed fallback in one arm leaves the value varying with the item in the other, even through a
  // helper call. That is weak evidence, like a transformed `??` fallback.
  if (walk.path !== 'value' && scope.evidence === 'output') return false;
  const withCall = { ...walk, allowCall: true };
  if (isCheapFallback(origin.whenFalse)) return resolvesToIteration(scope, origin.whenTrue, withCall);
  return isCheapFallback(origin.whenTrue) && resolvesToIteration(scope, origin.whenFalse, withCall);
}

function isFallbackOperator(origin: Node): origin is BinaryExpression {
  return (
    ts.isBinaryExpression(origin) &&
    (origin.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
      origin.operatorToken.kind === ts.SyntaxKind.BarBarToken)
  );
}

function resolvesCall(scope: IterationScope, origin: CallExpression, walk: IterationWalk): boolean {
  const source = walk.path === 'value' && boundedStringPrefixReceiver(origin, scope.checker);
  if (source && resolvesToIteration(scope, source, { ...initialWalk, depth: walk.depth, allowCall: false }))
    return true;
  // Keep direct argument evidence. A varying receiver or a fallback argument can still yield a shared result.
  const argumentWalk: IterationWalk = { ...walk, allowObjectLiteral: false, allowCall: true, path: 'call-input' };
  return walk.allowCall && origin.arguments.some((argument) => resolvesToIteration(scope, argument, argumentWalk));
}

function resolvesObjectLiteral(scope: IterationScope, origin: ObjectLiteralExpression, walk: IterationWalk): boolean {
  const names = origin.properties
    .filter((property) => !ts.isSpreadAssignment(property))
    .map((property) => staticPropertyName(property.name));
  if (names.includes(undefined) || new Set(names).size !== names.length) return false;
  const lastSpread = origin.properties.reduce(
    (last, property, index) => (ts.isSpreadAssignment(property) ? index : last),
    -1,
  );
  return origin.properties.some((property, index) => {
    if (ts.isSpreadAssignment(property)) return resolvesToIteration(scope, property.expression, walk);
    // A later spread can overwrite this property with a value that does not vary.
    if (index < lastSpread) return false;
    if (ts.isPropertyAssignment(property)) return resolvesToIteration(scope, property.initializer, walk);
    return ts.isShorthandPropertyAssignment(property) && resolvesToIteration(scope, property.name, walk);
  });
}

function resolvesIdentifier(scope: IterationScope, origin: Identifier, walk: IterationWalk): boolean {
  const symbol = valueSymbol(origin, scope.checker);
  if (scope.symbols.has(symbol)) return true;
  const isDestructured = !!symbol?.valueDeclaration && ts.isBindingElement(symbol.valueDeclaration);
  const source = walk.depth < MAX_SOURCE_DEPTH ? constSource(origin, scope.checker) : undefined;
  if (!source || (isDestructured && ts.isConditionalExpression(source))) return false;
  return resolvesToIteration(scope, source, {
    ...walk,
    depth: walk.depth + 1,
    allowObjectLiteral: walk.allowObjectLiteral && !isDestructured,
  });
}

function resolvesToIteration(scope: IterationScope, expression: Expression, walk: IterationWalk): boolean {
  const origin = unwrapExpression(expression);
  const nested = { ...walk, allowObjectLiteral: false };
  if (ts.isConditionalExpression(origin)) return resolvesConditional(scope, origin, walk);
  if (isFallbackOperator(origin))
    // A transformed fallback is weak evidence. It may lower priority for a
    // row-local update, but cannot justify dropping the finding.
    return (
      (walk.path === 'value' || scope.evidence !== 'output') &&
      isCheapFallback(origin.right) &&
      resolvesToIteration(scope, origin.left, { ...initialWalk, depth: walk.depth, allowCall: false })
    );
  if (ts.isAwaitExpression(origin)) return resolvesToIteration(scope, origin.expression, walk);
  if (ts.isTemplateExpression(origin))
    return origin.templateSpans.some((span) => resolvesToIteration(scope, span.expression, nested));
  if (ts.isPropertyAccessExpression(origin)) return resolvesToIteration(scope, origin.expression, nested);
  if (ts.isElementAccessExpression(origin))
    return (
      resolvesToIteration(scope, origin.expression, nested) ||
      resolvesToIteration(scope, origin.argumentExpression, nested)
    );
  if (ts.isCallExpression(origin)) return resolvesCall(scope, origin, walk);
  if (walk.allowObjectLiteral && ts.isObjectLiteralExpression(origin))
    return resolvesObjectLiteral(scope, origin, walk);
  return ts.isIdentifier(origin) && resolvesIdentifier(scope, origin, walk);
}

function dependsOnIteration(
  value: Expression,
  serialize: CallExpression,
  loop: Node,
  checker: CheckerAdapter,
  evidence: EvidenceKind = 'output',
): boolean {
  const symbols = new Set(iterationBindings(loop).map((name) => checker.getSymbolAtLocation(name)));
  symbols.delete(undefined);
  if (symbols.size === 0) return false;
  const scope: IterationScope = { symbols, checker, evidence };
  const objectWalk: IterationWalk = { ...initialWalk, allowObjectLiteral: true };
  const noCallWalk: IterationWalk = { ...objectWalk, allowCall: false };

  // Whole-object output can depend on any field. A selected member cannot inherit proof from siblings.
  const selected = freshSelectedProperty(value, serialize, checker);
  if (selected && resolvesToIteration(scope, selected, objectWalk)) return true;
  const binding = unwrapExpression(value);
  if (ts.isIdentifier(binding)) {
    const declaration = valueSymbol(binding, checker)?.valueDeclaration;
    const initializer = declaration && ts.isVariableDeclaration(declaration) && constSource(binding, checker);
    // Resolve this one local choice before walking aliases in each arm. Nested choices do not reset the limit.
    if (initializer && ts.isConditionalExpression(initializer))
      return resolvesToIteration(scope, initializer, objectWalk);
  }
  if (resolvesToIteration(scope, value, objectWalk)) return true;
  if (!ts.isIdentifier(binding)) return false;
  const alternatives = conditionalAssignments(binding, loop, checker);
  return alternatives.length > 0 && alternatives.every((branch) => resolvesToIteration(scope, branch, noCallWalk));
}

export { dependsOnIteration, isCheapFallback, isDirectIterationValue, isLiteralScalar };
