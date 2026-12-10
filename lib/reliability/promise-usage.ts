import { isDefaultLibrary, ts } from '../performance/engine/compiler.js';
import { isStandardArrayCall } from '../performance/collections/repeated.js';
import {
  constInitializer,
  importedMember,
  isUnshadowedGlobal,
  staticMemberName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { findingAt } from './source-helpers.js';
import { walkNodes } from './walk.js';
import type {
  ArrowFunction,
  AwaitExpression,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  NewExpression,
  Node,
  SourceFile,
  Statement,
  TryStatement,
} from 'typescript';
import type { CheckerAdapter, Finding, SymbolAdapter, TypeAdapter } from '../shared/types.js';

const predicates = new Set(['every', 'filter', 'find', 'findIndex', 'some']);

function definitelyThenable(type: TypeAdapter, checker: CheckerAdapter): boolean {
  const members = type.isUnion() ? (type.types ?? []) : [type];
  return (
    members.length > 0 &&
    members.every((member) => {
      if (!member.getProperty('then')) return false;
      const awaited = checker.getAwaitedType(member);
      return awaited !== undefined && awaited !== member;
    })
  );
}

function nativeArrayPredicateMember(call: CallExpression, checker: CheckerAdapter) {
  const member = call.expression;
  if (!ts.isPropertyAccessExpression(member) && !ts.isElementAccessExpression(member)) return;
  const name = staticMemberName(member);
  if (!name || !predicates.has(name) || !isStandardArrayCall(call, checker)) return;
  // A custom type can borrow a library call signature through an indexed access type.
  const receiver = checker.getTypeAtLocation(member.expression);
  const types = receiver.isUnion() ? (receiver.types ?? []) : [receiver];
  if (types.length > 0 && types.every((type) => checker.isArrayType(type) || checker.isTupleType?.(type)))
    return { receiver: member.expression, name };
}

function declaredAsync(predicate: Expression, checker: CheckerAdapter): boolean {
  if (isAsyncFunction(predicate)) return true;
  if (!ts.isIdentifier(predicate)) return false;
  const initializer = constInitializer(predicate, checker);
  if (initializer) return isAsyncFunction(initializer);
  const declaration = checker.getSymbolAtLocation(predicate)?.valueDeclaration;
  return declaration !== undefined && ts.isFunctionDeclaration(declaration) && isAsyncFunction(declaration);
}

function asyncArrayPredicate(
  call: CallExpression,
  checker: CheckerAdapter,
  getSourceWrites: GetSourceWrites,
  strictNullChecks: boolean,
): Expression | undefined {
  const predicate = unwrapExpression(call.arguments[0]);
  if (!predicate || ts.isSpreadElement(predicate)) return;
  // Without strictNullChecks an optional `Promise<T> | undefined` field reads as `Promise<T>`, so
  // only an async function proves that every call returns a promise.
  if (!strictNullChecks && !declaredAsync(predicate, checker)) return;
  const member = nativeArrayPredicateMember(call, checker);
  if (!member) return;
  const signatures = checker.getTypeAtLocation(predicate).getCallSignatures();
  if (
    signatures.length &&
    signatures.every((signature) => definitelyThenable(checker.getReturnTypeOfSignature(signature), checker))
  ) {
    const writes = getSourceWrites(call.getSourceFile()).arrayMembers;
    const key = writes.size ? arrayMemberIdentity(member.receiver, member.name, checker) : undefined;
    if (!key || !writes.get(key.receiver)?.has(key.path)) return predicate;
  }
}

function isAsyncFunction(node: Expression | FunctionDeclaration): boolean {
  if (!ts.isArrowFunction(node) && !ts.isFunctionDeclaration(node) && !ts.isFunctionExpression(node)) return false;
  // Calling an async generator returns an iterator rather than the promise this rule diagnoses.
  return (
    !('asteriskToken' in node && node.asteriskToken) &&
    Boolean(ts.getCombinedModifierFlags(node) & ts.ModifierFlags.Async)
  );
}

interface SourceWrites {
  bindings: Set<SymbolAdapter>;
  arrayMembers: Map<Node | SymbolAdapter, Set<string>>;
  globalPromiseProperty: boolean;
}

type GetSourceWrites = (sourceFile: SourceFile) => SourceWrites;
const sourceWritesByChecker = new WeakMap<CheckerAdapter, WeakMap<SourceFile, SourceWrites>>();
const aliasTargetsByChecker = new WeakMap<CheckerAdapter, WeakMap<Expression, Expression>>();

function constAliasTarget(expression: Expression, checker: CheckerAdapter): Expression {
  const start = unwrapExpression(expression);
  if (!ts.isIdentifier(start)) return start;
  let targets = aliasTargetsByChecker.get(checker);
  if (!targets) aliasTargetsByChecker.set(checker, (targets = new WeakMap()));

  let target: Expression = start;
  const visited = new Set<Expression>();
  while (ts.isIdentifier(target)) {
    if (visited.has(target)) return target;
    const cached = targets.get(target);
    if (cached) {
      target = cached;
      break;
    }
    const initializer = constInitializer(target, checker);
    if (!initializer) break;
    visited.add(target);
    target = initializer;
  }

  // Different call sites share initializer nodes. Cache that shared path instead of each occurrence.
  for (const alias of visited) if (alias !== start) targets.set(alias, target);
  return target;
}

function thisReceiverIdentity(target: Node): { receiver: Node; classSide?: 'static' | 'instance' } {
  let child = target;
  for (let parent = target.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isClassLike(parent)) {
      const staticMember =
        ts.isClassStaticBlockDeclaration(child) ||
        (ts.canHaveModifiers(child) &&
          ts.getModifiers(child)?.some(({ kind }) => kind === ts.SyntaxKind.StaticKeyword));
      return { receiver: parent, classSide: staticMember ? 'static' : 'instance' };
    }
    // Arrows inherit this. A non-class method or ordinary function binds its own this.
    if (ts.isFunctionLike(parent) && !ts.isArrowFunction(parent) && !ts.isClassLike(parent.parent))
      return { receiver: parent };
  }
  return { receiver: target.getSourceFile() };
}

function arrayMemberIdentity(expression: Expression, name: string, checker: CheckerAdapter) {
  let target = constAliasTarget(expression, checker);
  // Static paths distinguish unrelated members on the same object and normalize dot and bracket access.
  const visited = new Set<Expression>();
  const path = [name];
  while (ts.isPropertyAccessExpression(target) || ts.isElementAccessExpression(target)) {
    const member = staticMemberName(target);
    if (!member || visited.has(target)) return;
    visited.add(target);
    path.push(member);
    target = constAliasTarget(target.expression, checker);
  }
  if (target.kind === ts.SyntaxKind.ThisKeyword) {
    const { receiver, classSide } = thisReceiverIdentity(target);
    if (classSide) path.push(classSide);
    return { receiver, path: JSON.stringify(path) };
  }
  const receiver = ts.isIdentifier(target) ? (checker.getSymbolAtLocation(target) ?? target) : target;
  return { receiver, path: JSON.stringify(path) };
}

function sourceWriteLookup(checker: CheckerAdapter): GetSourceWrites {
  const writtenByFile = sourceWritesByChecker.get(checker) ?? new WeakMap<SourceFile, SourceWrites>();
  sourceWritesByChecker.set(checker, writtenByFile);
  return (sourceFile) => {
    const cached = writtenByFile.get(sourceFile);
    if (cached) return cached;
    // Textual order cannot establish runtime order across callbacks; any matching write makes the built-in uncertain.
    const writes: SourceWrites = { bindings: new Set(), arrayMembers: new Map(), globalPromiseProperty: false };
    walkNodes(sourceFile, (node) => {
      if (ts.isIdentifier(node)) {
        if (!ts.isAssignmentTarget(node)) return;
        const parent = node.parent;
        const symbol =
          ts.isShorthandPropertyAssignment(parent) && parent.name === node
            ? checker.getShorthandAssignmentValueSymbol(parent)
            : checker.getSymbolAtLocation(node);
        if (symbol) writes.bindings.add(symbol);
      } else if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) {
        const name = staticMemberName(node);
        if (!name || (name !== 'Promise' && !predicates.has(name)) || !ts.isAssignmentTarget(node)) return;
        if (name === 'Promise') {
          writes.globalPromiseProperty ||= isUnshadowedGlobal(
            constAliasTarget(node.expression, checker),
            'globalThis',
            checker,
          );
          return;
        }
        const key = arrayMemberIdentity(node.expression, name, checker);
        if (!key) return;
        const members = writes.arrayMembers.get(key.receiver) ?? new Set<string>();
        members.add(key.path);
        writes.arrayMembers.set(key.receiver, members);
      }
    });
    writtenByFile.set(sourceFile, writes);
    return writes;
  };
}

type ExecutorFunction = ArrowFunction | FunctionDeclaration | FunctionExpression;

function asyncExecutor(
  executor: Expression,
  checker: CheckerAdapter,
  getSourceWrites: GetSourceWrites,
): ExecutorFunction | undefined {
  let definition = executor;
  if (ts.isIdentifier(executor)) {
    const initializer = constInitializer(executor, checker);
    if (initializer) definition = initializer;
    else {
      const binding = checker.getSymbolAtLocation(executor);
      const declaration = binding?.valueDeclaration;
      if (
        !binding ||
        !declaration ||
        !ts.isFunctionDeclaration(declaration) ||
        !declaration.body ||
        !isAsyncFunction(declaration)
      )
        return;
      return getSourceWrites(declaration.getSourceFile()).bindings.has(binding) ? undefined : declaration;
    }
  }
  if ((ts.isArrowFunction(definition) || ts.isFunctionExpression(definition)) && isAsyncFunction(definition))
    return definition;
}

function containsAwait(node: Node): boolean {
  if (ts.isAwaitExpression(node) || (ts.isForOfStatement(node) && node.awaitModifier)) return true;
  // A nested function's awaits reject that function's own promise, not the executor's.
  if (ts.isFunctionLike(node)) return false;
  return ts.forEachChild(node, containsAwait) ?? false;
}

function isCallTo(expression: Expression, binding: SymbolAdapter, checker: CheckerAdapter): boolean {
  const call = unwrapExpression(expression);
  if (!ts.isCallExpression(call)) return false;
  const callee = unwrapExpression(call.expression);
  return ts.isIdentifier(callee) && checker.getSymbolAtLocation(callee) === binding;
}

function bindingCall(statement: Statement, binding: SymbolAdapter, checker: CheckerAdapter) {
  const expression =
    ts.isExpressionStatement(statement) || ts.isReturnStatement(statement) ? statement.expression : undefined;
  const call = expression && unwrapExpression(expression);
  return call && ts.isCallExpression(call) && isCallTo(call, binding, checker) ? call : undefined;
}

function callsBinding(statement: Statement, binding: SymbolAdapter, checker: CheckerAdapter): boolean {
  return bindingCall(statement, binding, checker) !== undefined;
}

// Every path must reach the reject call before any other statement that could throw first. Returns the expressions
// evaluated on the way there (branch conditions and reject arguments), which can still fail before reject runs.
function rejectsFirst(
  statements: readonly Statement[],
  binding: SymbolAdapter,
  checker: CheckerAdapter,
  evaluated: Expression[] = [],
): Expression[] | undefined {
  for (const statement of statements) {
    const call = bindingCall(statement, binding, checker);
    if (call) return [...evaluated, ...call.arguments];
    if (ts.isBlock(statement)) return rejectsFirst(statement.statements, binding, checker, evaluated);
    if (!ts.isIfStatement(statement)) return;
    const thenEvaluated = rejectsFirst([statement.thenStatement], binding, checker, [statement.expression]);
    if (!thenEvaluated) return;
    evaluated = [...evaluated, ...thenEvaluated];
    if (statement.elseStatement) return rejectsFirst([statement.elseStatement], binding, checker, evaluated);
  }
}

function executorParameter(executor: ExecutorFunction, index: number, checker: CheckerAdapter) {
  const name = executor.parameters[index]?.name;
  return name && ts.isIdentifier(name) ? checker.getSymbolAtLocation(name) : undefined;
}

const promiseTimerModules = new Set(['node:timers/promises', 'timers/promises']);

// The promise form of setTimeout only rejects through an abort signal in its third argument.
function awaitsPlainDelay(node: AwaitExpression, checker: CheckerAdapter): boolean {
  const call = unwrapExpression(node.expression);
  if (!ts.isCallExpression(call) || call.arguments.length > 2 || call.arguments.some(ts.isSpreadElement)) return false;
  const imported = importedMember(call.expression, checker);
  return imported?.exported === 'setTimeout' && promiseTimerModules.has(imported.module);
}

interface FailureScan {
  checker: CheckerAdapter;
  resolve: SymbolAdapter | undefined;
  reject: SymbolAdapter | undefined;
}

// Whether an unforwarded await or explicit throw in the executor's own code can reject its ignored promise before
// settling the outer one. Unexpected synchronous errors are left to forwardsEveryFailure.
function unforwardedFailure(node: Node, scan: FailureScan): boolean {
  if (ts.isFunctionLike(node)) return false;
  if (ts.isThrowStatement(node) || (ts.isForOfStatement(node) && node.awaitModifier)) return true;
  if (ts.isAwaitExpression(node) && !awaitsPlainDelay(node, scan.checker)) return true;
  // The finally still runs after the catch, so a failure there can skip a later resolve.
  if (ts.isTryStatement(node) && forwardsToReject(node, scan) !== undefined)
    return node.finallyBlock !== undefined && unforwardedFailure(node.finallyBlock, scan);
  return ts.forEachChild(node, (child) => unforwardedFailure(child, scan)) ?? false;
}

// A catch that calls reject first settles the outer promise on every failure in its try block, including from
// inside a loop, and anything the catch does afterwards runs once callers are already settled. An await before
// that call can fail first, so it does not forward; the returned expressions still run synchronously before it.
function forwardsToReject({ catchClause }: TryStatement, { reject, checker }: FailureScan): Expression[] | undefined {
  if (!catchClause || !reject) return;
  const evaluated = rejectsFirst(catchClause.block.statements, reject, checker);
  return evaluated?.some(containsAwait) ? undefined : evaluated;
}

function failureScan(executor: ExecutorFunction, checker: CheckerAdapter): FailureScan | undefined {
  const body = executor.body;
  if (!body) return;
  return {
    checker,
    resolve: executorParameter(executor, 0, checker),
    reject: executorParameter(executor, 1, checker),
  };
}

function bodyRoots(executor: ExecutorFunction): readonly Node[] {
  const body = executor.body;
  if (!body) return [];
  return ts.isBlock(body) ? body.statements : [body];
}

// Values whose evaluation cannot throw, so passing them to resolve or reject cannot fail first.
function evaluatesSafely(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(expression);
  if (
    ts.isIdentifier(value) ||
    ts.isStringLiteral(value) ||
    ts.isNumericLiteral(value) ||
    ts.isNoSubstitutionTemplateLiteral(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword ||
    value.kind === ts.SyntaxKind.ThisKeyword
  )
    return true;
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.InstanceOfKeyword)
    return evaluatesSafely(value.left, checker) && ts.isIdentifier(unwrapExpression(value.right));
  return (
    ts.isNewExpression(value) &&
    isUnshadowedGlobal(unwrapExpression(value.expression), 'Error', checker) &&
    (value.arguments ?? []).every((argument) => evaluatesSafely(argument, checker))
  );
}

function settlesSafely(expression: Expression, scan: FailureScan): boolean {
  const call = unwrapExpression(expression);
  if (!ts.isCallExpression(call) || !call.arguments.every((argument) => evaluatesSafely(argument, scan.checker)))
    return false;
  return [scan.resolve, scan.reject].some((binding) => binding !== undefined && isCallTo(call, binding, scan.checker));
}

// Any other iterable can throw from its iterator protocol before the loop body runs.
function iteratesArray(expression: Expression, checker: CheckerAdapter): boolean {
  const type = checker.getTypeAtLocation(expression);
  const members = type.isUnion() ? (type.types ?? []) : [type];
  return members.length > 0 && members.every((member) => checker.isArrayType(member) || checker.isTupleType?.(member));
}

// Proves a statement cannot raise anything the outer promise would miss: it only settles with values that cannot
// throw, sits in a try whose catch rejects first, or nests such statements under conditions and loops over bindings.
function forwardsEveryFailure(node: Node, scan: FailureScan): boolean {
  const forwarded = (child: Node | undefined) => child === undefined || forwardsEveryFailure(child, scan);
  const safe = (expression: Expression) => evaluatesSafely(expression, scan.checker);
  if (ts.isEmptyStatement(node)) return true;
  if (ts.isBlock(node)) return node.statements.every(forwarded);
  if (ts.isExpressionStatement(node)) return settlesSafely(node.expression, scan);
  if (ts.isReturnStatement(node)) return node.expression === undefined || settlesSafely(node.expression, scan);
  if (ts.isIfStatement(node))
    return safe(node.expression) && forwarded(node.thenStatement) && forwarded(node.elseStatement);
  if (ts.isForOfStatement(node) && !node.awaitModifier) {
    const declarations = ts.isVariableDeclarationList(node.initializer) ? node.initializer.declarations : [];
    return (
      declarations.length === 1 &&
      ts.isIdentifier(declarations[0].name) &&
      safe(node.expression) &&
      iteratesArray(node.expression, scan.checker) &&
      forwarded(node.statement)
    );
  }
  if (!ts.isTryStatement(node)) return false;
  const evaluated = forwardsToReject(node, scan);
  return evaluated !== undefined && evaluated.every(safe) && forwarded(node.finallyBlock);
}

function executorForwardsEveryFailure(executor: ExecutorFunction, scan: FailureScan): boolean {
  const body = executor.body;
  if (!body) return true;
  return ts.isBlock(body)
    ? body.statements.every((statement) => forwardsEveryFailure(statement, scan))
    : settlesSafely(body, scan);
}

function mayLeaveCallersPending(executor: ExecutorFunction, scan: FailureScan): boolean {
  return bodyRoots(executor).some((root) => unforwardedFailure(root, scan));
}

function timerSettles(expression: Expression | undefined, settlers: SymbolAdapter[], checker: CheckerAdapter) {
  const call = expression && unwrapExpression(expression);
  if (
    !call ||
    !ts.isCallExpression(call) ||
    !isUnshadowedGlobal(unwrapExpression(call.expression), 'setTimeout', checker)
  )
    return false;
  const callback = unwrapExpression(call.arguments[0]);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return false;
  const body = callback.body;
  return settlers.some((settler) =>
    ts.isBlock(body)
      ? body.statements.some((statement) => callsBinding(statement, settler, checker))
      : isCallTo(body, settler, checker),
  );
}

// A timer armed unconditionally before the first await settles the outer promise even when the awaited work
// fails, so callers cannot stay pending; the failure itself still surfaces as an unhandled rejection.
function armsSettlingTimer(executor: ExecutorFunction, checker: CheckerAdapter): boolean {
  const body = executor.body;
  if (!body || !ts.isBlock(body)) return false;
  const settlers = [0, 1]
    .map((index) => executorParameter(executor, index, checker))
    .filter((binding): binding is SymbolAdapter => binding !== undefined);
  for (const statement of body.statements) {
    if (containsAwait(statement)) return false;
    if (ts.isExpressionStatement(statement)) {
      if (timerSettles(statement.expression, settlers, checker)) return true;
    } else if (ts.isVariableStatement(statement)) {
      const declarations = statement.declarationList.declarations;
      if (declarations.some(({ initializer }) => timerSettles(initializer, settlers, checker))) return true;
    } else return false;
  }
  return false;
}

interface IgnoredExecutor {
  executor: Expression;
  contextualReason?: string;
}

function ignoredAsyncExecutor(
  node: NewExpression,
  checker: CheckerAdapter,
  getSourceWrites: GetSourceWrites,
): IgnoredExecutor | undefined {
  const executor = unwrapExpression(node.arguments?.[0]);
  const constructor = unwrapExpression(node.expression);
  if (!executor || !isUnshadowedGlobal(constructor, 'Promise', checker)) return;
  const declaration = checker.getResolvedSignature(node)?.declaration;
  if (
    declaration &&
    ts.isInterfaceDeclaration(declaration.parent) &&
    declaration.parent.name.text === 'PromiseConstructor' &&
    isDefaultLibrary(checker, declaration.getSourceFile())
  ) {
    const definition = asyncExecutor(executor, checker, getSourceWrites);
    const scan = definition && failureScan(definition, checker);
    if (!definition || !scan) return;
    const writes = getSourceWrites(node.getSourceFile());
    const binding = checker.getSymbolAtLocation(constructor);
    if (writes.globalPromiseProperty || (binding && writes.bindings.has(binding))) return;
    if (!mayLeaveCallersPending(definition, scan)) {
      if (executorForwardsEveryFailure(definition, scan)) return;
      return {
        executor,
        contextualReason:
          'The executor has no unforwarded await or throw, so only an unexpected synchronous error would be lost.',
      };
    }
    if (!armsSettlingTimer(definition, checker)) return { executor };
    return {
      executor,
      contextualReason:
        'A timer armed before the first await settles the outer promise, so callers cannot stay pending. A failure in the awaited work is still an unhandled rejection.',
    };
  }
}

function checkPromiseUsage(
  sourceFile: SourceFile,
  file: string,
  checker: CheckerAdapter,
  strictNullChecks: boolean,
): Finding[] {
  const findings: Finding[] = [];
  const getSourceWrites = sourceWriteLookup(checker);
  walkNodes(sourceFile, (node) => {
    if (ts.isCallExpression(node)) {
      const predicate = asyncArrayPredicate(node, checker, getSourceWrites, strictNullChecks);
      if (predicate)
        findings.push(
          findingAt(
            sourceFile,
            file,
            predicate,
            'async-array-predicate',
            'This array method tests each result immediately. A promise object is truthy even when it fulfills with false.',
          ),
        );
    } else if (ts.isNewExpression(node)) {
      const ignored = ignoredAsyncExecutor(node, checker, getSourceWrites);
      if (!ignored) return;
      const finding = findingAt(
        sourceFile,
        file,
        ignored.executor,
        'async-promise-executor',
        'The Promise constructor ignores the promise returned by its async executor. If that executor rejects without forwarding the error, callers can stay pending.',
      );
      findings.push(ignored.contextualReason ? { ...finding, contextualReason: ignored.contextualReason } : finding);
    }
  });
  return findings;
}

export { checkPromiseUsage };
