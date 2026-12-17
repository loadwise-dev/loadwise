import { syntaxKindSet, ts } from '../../shared/analysis/compiler.js';
import { configuredBatchReason, isSmallLiteralWithFixedPushes } from './promise-batch-bounds.js';
import {
  BOUNDED_COLLECTION_REASON,
  collectionProvenance,
  loopDomainProvenance,
} from '../analysis/collection-provenance.js';
import type { CollectionProvenance } from '../analysis/collection-provenance.js';
import { hasPromiseType } from '../async/awaits.js';
import { isThenableType } from '../../shared/analysis/thenable-type.js';
import {
  COLLECTION_TRANSFORMS,
  SCALAR_TYPE_FLAGS,
  directlyTruncatedBeforeUse,
  hasDeclaredReadonlyTupleBound,
  isFreshLiteralAlias,
  isUnboundedCollection,
  promiseAllInput,
} from './unbounded-collection.js';
import {
  isLoopBoundedBatch,
  isOnlyMeasured,
  mappedTask,
  schedulesLimitedWork,
  sharedSemaphoreCoverage,
} from './promise-schedulers.js';
import { staticMemberName, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import {
  constSource,
  singleUseConstSource,
  containsMatchingNode,
  enclosingLoop,
  identifiersByName,
  isGlobalMethodCall,
  valueSymbol,
} from './phase5-ast.js';
import type { ArrowFunction, CallExpression, Expression, FunctionExpression, Identifier, Node } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ReportDetails } from '../../shared/types.js';
import { isLoopStatement } from '../../shared/analysis/ast-helpers.js';

function isChunkingLoop(loopNode: Node): boolean {
  if (!isLoopStatement(loopNode)) return false;
  return containsMatchingNode(
    loopNode,
    (node) =>
      (ts.isPropertyAccessExpression(node) && node.name.text === 'slice') ||
      (ts.isIdentifier(node) && /(?:chunk|batch)/i.test(node.text)),
    false,
  );
}

const DB_QUERY_METHODS = new Set([
  'query',
  'execute',
  'findUnique',
  'findUniqueOrThrow',
  'findFirst',
  'findFirstOrThrow',
  'findMany',
  'findOne',
  'findById',
]);

function isDbQueryInMap(arg: Expression): boolean {
  if (!ts.isCallExpression(arg) || !ts.isPropertyAccessExpression(arg.expression)) return false;
  if (arg.expression.name.text !== 'map') return false;
  return containsMatchingNode(
    arg,
    (node) =>
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      DB_QUERY_METHODS.has(node.expression.name.text),
    false,
  );
}

function pushesSettledBatch(reference: Identifier, checker: CheckerAdapter): boolean {
  const member = reference.parent;
  if (!ts.isPropertyAccessExpression(member) || member.expression !== reference || member.name.text !== 'push')
    return false;
  const call = member.parent;
  if (!ts.isCallExpression(call) || call.expression !== member || call.arguments.length !== 1) return false;
  const [argument] = call.arguments;
  if (!ts.isSpreadElement(argument)) return false;
  const batch = unwrapExpression(argument.expression);
  const awaited = ts.isIdentifier(batch) ? singleUseConstSource(batch, checker) : batch;
  if (!awaited || !ts.isAwaitExpression(awaited)) return false;
  const aggregate = unwrapExpression(awaited.expression);
  return ts.isCallExpression(aggregate) && isGlobalMethodCall(aggregate, 'Promise', 'all', checker);
}

// A helper-local accumulator can prove settlement even when dependency types are unavailable.
function awaitsLocalSettledBatches(source: Expression, checker: CheckerAdapter): boolean {
  const call = unwrapExpression(source);
  if (!ts.isCallExpression(call)) return false;
  const callee = unwrapExpression(call.expression);
  if (!ts.isIdentifier(callee)) return false;
  const symbol = valueSymbol(callee, checker);
  const helper = symbol?.valueDeclaration;
  const file = call.getSourceFile();
  if (!helper || !ts.isFunctionDeclaration(helper) || !helper.body || helper.getSourceFile() !== file) return false;
  if (
    (identifiersByName(file).get(callee.text) ?? []).some(
      (node) => ts.isAssignmentTarget(node) && valueSymbol(node, checker) === symbol,
    )
  )
    return false;
  const returned = helper.body.statements.at(-1);
  if (!returned || !ts.isReturnStatement(returned) || !returned.expression) return false;
  const result = unwrapExpression(returned.expression);
  if (!ts.isIdentifier(result)) return false;
  const initial = constSource(result, checker);
  if (!initial || !ts.isArrayLiteralExpression(initial) || initial.elements.length) return false;
  const binding = valueSymbol(result, checker);
  const declaration = binding?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  if (ts.findAncestor(declaration, ts.isFunctionLike) !== helper) return false;
  if (containsMatchingNode(helper.body, (node) => ts.isReturnStatement(node) && node !== returned)) return false;
  const references = (identifiersByName(helper.body).get(result.text) ?? []).filter(
    (reference) =>
      reference !== declaration.name && reference !== result && valueSymbol(reference, checker) === binding,
  );
  return references.length > 0 && references.every((reference) => pushesSettledBatch(reference, checker));
}

function isAlreadyResolvedCollection(
  value: Expression,
  source: Expression | undefined,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isIdentifier(value)) return false;
  if (!source || !ts.isAwaitExpression(source)) return false;
  const array = checker.getTypeAtLocation(value);
  if (!checker.isArrayType(array)) return false;
  const [item] = checker.getTypeArguments(array);
  if (!item) return false;
  const elementTypes = item.isUnion() ? (item.types ?? []) : [item];
  // An object with no declared then property can still hold a promise structurally.
  const scalarElements =
    elementTypes.length > 0 && elementTypes.every((type) => (type.flags & SCALAR_TYPE_FLAGS) !== 0);
  return scalarElements || awaitsLocalSettledBatches(source.expression, checker);
}

// The receiver a chain of size-preserving transforms starts from: `items` in `items.filter(f).map(g)`.
function transformChainRoot(collection: CallExpression): Expression {
  let value: Expression = collection;
  while (ts.isCallExpression(value)) {
    const callee = unwrapExpression(value.expression);
    if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) break;
    const method = staticMemberName(callee);
    if (method === undefined || method === 'flatMap' || (!COLLECTION_TRANSFORMS.has(method) && method !== 'slice'))
      break;
    value = unwrapExpression(callee.expression);
  }
  return value;
}

// A single-use const can hold any helper's result, so the alias stays reported unless its
// transforms start from a provably small collection, as the inline spelling of a literal does.
function transformsSmallCollection(source: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(source);
  if (!ts.isCallExpression(value)) return false;
  const root = transformChainRoot(value);
  if (ts.isArrayLiteralExpression(root)) return !root.elements.some(ts.isSpreadElement);
  return (
    hasDeclaredReadonlyTupleBound(root, checker) ||
    (ts.isIdentifier(root) && isSmallLiteralWithFixedPushes(root, checker))
  );
}

function promiseAllMessage(input: Expression, checker: CheckerAdapter, settled: boolean): string {
  if (settled)
    return 'Promise.allSettled runs over an unbounded collection without a concurrency limit, risking memory spikes or downstream saturation.';
  // A mutable initializer can guide the message, never establish a batch size or concurrency bound.
  const declaration = ts.isIdentifier(input) && valueSymbol(input, checker)?.valueDeclaration;
  const initial = declaration && ts.isVariableDeclaration(declaration) && unwrapExpression(declaration.initializer);
  if (initial && ts.isArrayLiteralExpression(initial))
    return 'Promise.all waits on a batch with no clear size limit. Check concurrency where work starts. Even a queue that limits concurrency can retain a pending promise per item and exhaust memory.';
  const coverage = sharedSemaphoreCoverage(input, checker);
  if (coverage === 'mapper')
    return 'The semaphore limits concurrent work. Mapping the collection still creates one promise per item before awaiting Promise.all.';
  if (coverage === 'try')
    return 'The mapper acquires a shared semaphore before starting work. Check whether the catch handler starts additional work without a concurrency limit. Mapping still creates one promise per item.';
  return 'Promise.all runs over an unbounded collection without a concurrency limit, risking memory spikes or downstream saturation.';
}

// A guarded join on an existing field can drain work that started elsewhere.
// Keep a review note because this site alone cannot establish its producer's limit.
function waitsForExistingBatch(call: CallExpression, arg: Expression): boolean {
  if (
    !ts.isPropertyAccessExpression(arg) ||
    !ts.isIdentifier(arg.expression) ||
    !ts.isAwaitExpression(call.parent) ||
    !ts.isExpressionStatement(call.parent.parent)
  )
    return false;
  const statement = call.parent.parent;
  const branch =
    ts.isBlock(statement.parent) && statement.parent.statements.length === 1 ? statement.parent : statement;
  const guard = branch.parent;
  if (!ts.isIfStatement(guard) || guard.thenStatement !== branch) return false;
  const owner = ts.findAncestor(call, ts.isFunctionLike);
  if (
    !owner ||
    containsMatchingNode(
      owner,
      (node) =>
        ts.isPropertyAccessExpression(node) &&
        node.pos < guard.pos &&
        node.name.text === arg.name.text &&
        node.expression.getText() === arg.expression.getText(),
    )
  )
    return false;
  const test = guard.expression;
  const field =
    ts.isPropertyAccessExpression(test) && (test.name.text === 'size' || test.name.text === 'length')
      ? test.expression
      : test;
  return (
    ts.isPropertyAccessExpression(field) &&
    ts.isIdentifier(field.expression) &&
    field.expression.text === arg.expression.text &&
    field.name.text === arg.name.text
  );
}

const ELEMENT_MAPPERS = new Set(['map', 'flatMap']);
const PROVEN_UNBOUNDED_SOURCES = new Set(['database', 'request']);

// `rows.map(async (row) => ...)`: the collection and the callback that makes one element per item.
function mappedCollection(
  input: Expression,
): { collection: Expression; mapper: ArrowFunction | FunctionExpression } | undefined {
  const call = unwrapExpression(input);
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return;
  if (!ELEMENT_MAPPERS.has(call.expression.name.text)) return;
  const mapper = unwrapExpression(call.arguments[0]);
  if (!mapper || (!ts.isArrowFunction(mapper) && !ts.isFunctionExpression(mapper))) return;
  return { collection: call.expression.expression, mapper };
}

function isSettledValue(call: CallExpression, checker: CheckerAdapter): boolean {
  return ['resolve', 'reject'].some((method) => isGlobalMethodCall(call, 'Promise', method, checker));
}

// Every element starts async work: by type, the callback returns a thenable and calls something that returns one,
// other than Promise.resolve or Promise.reject, on every path. An async callback that only computes a value
// does no I/O, and `(id, i) => (i < 3 ? send(id) : undefined)` starts work for three items only.
function startsAsyncWork(mapper: ArrowFunction | FunctionExpression, checker: CheckerAdapter): boolean {
  const signatures = checker.getTypeAtLocation(mapper).getCallSignatures();
  if (
    !signatures.length ||
    !signatures.every((signature) => isThenableType(checker.getReturnTypeOfSignature(signature), checker))
  )
    return false;
  return containsMatchingNode(
    mapper.body,
    (node) => ts.isCallExpression(node) && startsAsyncCall(node, checker) && runsOnEveryPath(node, mapper),
  );
}

const SHORT_CIRCUIT_OPERATORS = syntaxKindSet(() => [
  ts.SyntaxKind.AmpersandAmpersandToken,
  ts.SyntaxKind.BarBarToken,
  ts.SyntaxKind.QuestionQuestionToken,
]);

// Whether one part of `parent` runs only on some executions, such as a branch, a short-circuited
// operand, a loop body or an optional call.
function isConditionalPart(node: Node, parent: Node): boolean {
  if (ts.isConditionalExpression(parent) || ts.isIfStatement(parent))
    return node !== (ts.isIfStatement(parent) ? parent.expression : parent.condition);
  if (ts.isBinaryExpression(parent))
    return SHORT_CIRCUIT_OPERATORS.has(parent.operatorToken.kind) && node === parent.right;
  return (
    ts.isIterationStatement(parent, false) ||
    ts.isCaseOrDefaultClause(parent) ||
    ts.isCatchClause(parent) ||
    (ts.isCallExpression(parent) && !!parent.questionDotToken)
  );
}

// No branch, short circuit or earlier exit inside the mapper can skip `call`.
function runsOnEveryPath(call: CallExpression, mapper: ArrowFunction | FunctionExpression): boolean {
  if (call.questionDotToken) return false;
  for (let node: Node = call; node !== mapper.body; node = node.parent) {
    if (isConditionalPart(node, node.parent)) return false;
  }
  const exitsEarlier = (node: Node) =>
    (ts.isReturnStatement(node) || ts.isThrowStatement(node)) && node.end <= call.getStart();
  return !containsMatchingNode(mapper.body, exitsEarlier);
}

const SIZE_PROPERTIES = new Set(['length', 'size']);
const COMPARISON_OPERATORS = syntaxKindSet(() => [
  ts.SyntaxKind.LessThanToken,
  ts.SyntaxKind.LessThanEqualsToken,
  ts.SyntaxKind.GreaterThanToken,
  ts.SyntaxKind.GreaterThanEqualsToken,
  ts.SyntaxKind.EqualsEqualsToken,
  ts.SyntaxKind.EqualsEqualsEqualsToken,
  ts.SyntaxKind.ExclamationEqualsToken,
  ts.SyntaxKind.ExclamationEqualsEqualsToken,
]);

// `if (ids.length > 5) return;`, `ids.length = 5` or `ids.splice(5)` before the batch: something
// checks or truncates the item count, so the analyzer cannot claim nothing limits it.
function hasSizeGuardBefore(collection: Expression, call: CallExpression, checker: CheckerAdapter): boolean {
  const target = unwrapExpression(collection);
  const owner = ts.findAncestor(call.parent, ts.isFunctionLike) ?? call.getSourceFile();
  const isSameCollection = (expression: Expression): boolean => {
    const value = unwrapExpression(expression);
    if (ts.isIdentifier(value) && ts.isIdentifier(target))
      return valueSymbol(value, checker) === valueSymbol(target, checker);
    return value.getText() === target.getText();
  };
  return containsMatchingNode(owner, (node) => {
    if (node.end > call.getStart() || !ts.isPropertyAccessExpression(node) || !isSameCollection(node.expression))
      return false;
    const parent = node.parent;
    if (node.name.text === 'splice') return ts.isCallExpression(parent) && parent.expression === node;
    if (!SIZE_PROPERTIES.has(node.name.text) || !ts.isBinaryExpression(parent)) return false;
    const operator = parent.operatorToken.kind;
    return COMPARISON_OPERATORS.has(operator) || (operator === ts.SyntaxKind.EqualsToken && parent.left === node);
  });
}

function isProvenUnbounded(provenance: CollectionProvenance): boolean {
  return provenance.size === 'large' && !!provenance.source && PROVEN_UNBOUNDED_SOURCES.has(provenance.source);
}

function startsAsyncCall(expression: Expression, checker: CheckerAdapter): boolean {
  const call = unwrapExpression(expression);
  return (
    ts.isCallExpression(call) &&
    !isSettledValue(call, checker) &&
    isThenableType(checker.getTypeAtLocation(call), checker)
  );
}

// `for (const row of rows) promises.push(row.save())`: the provenance of the loops around every push into a local
// `const promises = []`, when each push starts async work; undefined otherwise.
function pushedLoopProvenance(input: Expression, context: PerformanceRuleContext): CollectionProvenance | undefined {
  if (!ts.isIdentifier(input)) return;
  const binding = valueSymbol(input, context.checker);
  const declaration = binding?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  const initial = unwrapExpression(declaration.initializer);
  if (!ts.isArrayLiteralExpression(initial) || initial.elements.length > 0) return;
  const owner = ts.findAncestor(declaration, ts.isFunctionLike);
  const pushes: CallExpression[] = [];
  let escapes = false;
  const visit = (node: Node): void => {
    if (ts.isIdentifier(node) && node !== input && node !== declaration.name) {
      if (valueSymbol(node, context.checker) === binding) {
        const access = node.parent;
        const call = access?.parent;
        if (ts.isPropertyAccessExpression(access) && access.name.text === 'push' && call && ts.isCallExpression(call))
          pushes.push(call);
        else escapes = true;
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(owner ?? declaration.getSourceFile());
  if (escapes || !pushes.length) return;
  if (!pushes.every((push) => push.arguments.length === 1 && startsAsyncCall(push.arguments[0], context.checker)))
    return;
  const domains = pushes.map((push) => loopDomainProvenance(push, context));
  return domains.every(isProvenUnbounded) ? domains[0] : undefined;
}

// Confirmed only when the input maps database rows or request input, which nothing caps, and each element does I/O.
function confirmedFanOut(
  input: Expression,
  call: CallExpression,
  context: PerformanceRuleContext,
): ReportDetails | undefined {
  const mapped = mappedCollection(input);
  if (mapped && hasSizeGuardBefore(mapped.collection, call, context.checker)) return;
  const provenance =
    mapped && startsAsyncWork(mapped.mapper, context.checker)
      ? collectionProvenance(mapped.collection, context)
      : pushedLoopProvenance(input, context);
  if (!provenance || !isProvenUnbounded(provenance)) return;
  return {
    confidence: 'confirmed',
    confidenceReason: `Every item of the ${provenance.reason} starts async work at once, and nothing limits the number of items.`,
  };
}

function checkUnboundedPromiseAll(call: CallExpression, context: PerformanceRuleContext, cliReason?: string): void {
  const settled = isGlobalMethodCall(call, 'Promise', 'allSettled', context.checker);
  if ((!settled && !isGlobalMethodCall(call, 'Promise', 'all', context.checker)) || call.arguments.length === 0) return;
  const arg = promiseAllInput(call.arguments[0]);
  if (ts.isArrayLiteralExpression(arg) || hasDeclaredReadonlyTupleBound(arg, context.checker)) return;
  const singleUseSource = ts.isIdentifier(arg) ? singleUseConstSource(arg, context.checker) : undefined;
  if (isAlreadyResolvedCollection(arg, singleUseSource, context.checker)) return;
  if (
    ts.isIdentifier(arg) &&
    (isFreshLiteralAlias(arg, context.checker) ||
      directlyTruncatedBeforeUse(arg, context.checker) ||
      isSmallLiteralWithFixedPushes(arg, context.checker) ||
      isLoopBoundedBatch(arg, context.checker))
  )
    return;
  const loop = enclosingLoop(call);
  if (loop && isChunkingLoop(loop)) return;
  const schedulerInput = (!settled && singleUseSource) || arg;
  const task = mappedTask(schedulerInput, context.checker);
  if (
    settled &&
    (!task ||
      !hasPromiseType(context.checker.getTypeAtLocation(task), context.checker) ||
      task.arguments.some((argument) => hasPromiseType(context.checker.getTypeAtLocation(argument), context.checker)))
  )
    return;
  if (task && schedulesLimitedWork(task, schedulerInput, context.checker)) return;
  if (isDbQueryInMap(arg)) return;
  if (ts.isCallExpression(arg) && !isUnboundedCollection(arg, context.checker)) return;
  if (singleUseSource && transformsSmallCollection(singleUseSource, context.checker)) return;
  const measuredSource = ts.isIdentifier(arg) ? isOnlyMeasured(arg, context.checker) : undefined;
  if (measuredSource && transformsSmallCollection(measuredSource, context.checker)) return;
  const reason =
    cliReason ??
    configuredBatchReason(schedulerInput, context.checker) ??
    (waitsForExistingBatch(call, arg)
      ? 'This waits for a batch already stored on an object. Check concurrency where the work starts.'
      : collectionProvenance(arg, context).size === 'bounded'
        ? BOUNDED_COLLECTION_REASON
        : undefined);
  const message = promiseAllMessage(schedulerInput, context.checker, settled);
  // Decided from the evidence alone; the settings keep a finding with a remaining reason contextual.
  const details = confirmedFanOut(singleUseSource ?? arg, call, context);
  context.report(call, 'unbounded-promise-all', message, reason, details);
}

export { checkUnboundedPromiseAll };
