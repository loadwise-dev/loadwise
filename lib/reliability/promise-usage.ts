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
  const pending = [node];
  for (let child = pending.pop(); child; child = pending.pop()) {
    if (ts.isAwaitExpression(child) || (ts.isForOfStatement(child) && child.awaitModifier)) return true;
    if (!ts.isFunctionLike(child))
      ts.forEachChild(child, (nested) => {
        pending.push(nested);
      });
  }
  return false;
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

// Every path must reach the reject call before any other statement that could throw first. Returns the expressions
// evaluated on the way there (branch conditions and reject arguments), which can still fail before reject runs.
function rejectsFirst(
  statements: readonly Statement[],
  binding: SymbolAdapter,
  checker: CheckerAdapter,
): Expression[] | undefined {
  const pending = [statements];
  const evaluated: Expression[] = [];
  for (let branch = pending.pop(); branch; branch = pending.pop()) {
    let settles = false;
    for (const statement of branch) {
      const call = bindingCall(statement, binding, checker);
      if (call) {
        for (const argument of call.arguments) evaluated.push(argument);
        settles = true;
        break;
      }
      if (ts.isBlock(statement)) {
        pending.push(statement.statements);
        settles = true;
        break;
      }
      if (!ts.isIfStatement(statement)) return;
      evaluated.push(statement.expression);
      pending.push([statement.thenStatement]);
      if (statement.elseStatement) {
        pending.push([statement.elseStatement]);
        settles = true;
        break;
      }
    }
    if (!settles) return;
  }
  return evaluated;
}

function executorParameter(executor: ExecutorFunction, index: number, checker: CheckerAdapter) {
  const name = executor.parameters[index]?.name;
  return name && ts.isIdentifier(name) ? checker.getSymbolAtLocation(name) : undefined;
}

const promiseTimerModules = new Set(['node:timers/promises', 'timers/promises']);

// Numeric arithmetic on initialized numeric parameters cannot invoke user-defined coercion.
function numericDelay(expression: Expression, checker: CheckerAdapter): boolean {
  const pending = [expression];
  for (let item = pending.pop(); item; item = pending.pop()) {
    const value = unwrapExpression(item);
    if (ts.isNumericLiteral(value)) continue;
    if (ts.isIdentifier(value)) {
      if (!initializedIdentifier(value, checker) || !(checker.getTypeAtLocation(value).flags & ts.TypeFlags.NumberLike))
        return false;
      continue;
    }
    if (!ts.isBinaryExpression(value) || value.operatorToken.kind !== ts.SyntaxKind.AsteriskToken) return false;
    pending.push(value.left, value.right);
  }
  return true;
}

function harmlessDelayOptions(expression: Expression, checker: CheckerAdapter): boolean {
  const options = unwrapExpression(expression);
  if (isUnshadowedGlobal(options, 'undefined', checker)) return true;
  return (
    ts.isObjectLiteralExpression(options) &&
    options.properties.every((property) => {
      if (!ts.isPropertyAssignment(property)) return false;
      const name = property.name;
      if (!ts.isIdentifier(name) && !ts.isStringLiteral(name)) return false;
      const value = unwrapExpression(property.initializer);
      return name.text === 'ref'
        ? value.kind === ts.SyntaxKind.TrueKeyword || value.kind === ts.SyntaxKind.FalseKeyword
        : name.text === 'signal' && isUnshadowedGlobal(value, 'undefined', checker);
    })
  );
}

// Timer delay validation and returned thenable adoption can reject before any later settlement.
function awaitsPlainDelay(node: AwaitExpression, checker: CheckerAdapter): boolean {
  const call = unwrapExpression(node.expression);
  if (!ts.isCallExpression(call) || call.arguments.length > 3 || call.arguments.some(ts.isSpreadElement)) return false;
  const imported = importedMember(call.expression, checker);
  if (imported?.exported !== 'setTimeout' || !promiseTimerModules.has(imported.module)) return false;
  const [delay, result, options] = call.arguments;
  return (
    safeTimerDelay(delay, checker) &&
    (!result || primitiveValue(result, checker)) &&
    (!options || harmlessDelayOptions(options, checker))
  );
}

interface FailureScan {
  checker: CheckerAdapter;
  resolve: SymbolAdapter | undefined;
  reject: SymbolAdapter | undefined;
}

function returnsThenable(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(expression);
  if (ts.isAwaitExpression(value)) return false;
  const type = checker.getTypeAtLocation(value);
  const members = type.isUnion() ? (type.types ?? []) : [type];
  return members.some((member) => definitelyThenable(member, checker));
}

// The async executor adopts a returned thenable after leaving local try/catch. It can also reject after its catch
// settles the outer promise. Those rejections remain unhandled, even though they cannot strand callers.
function classifyEscapingFailure(executor: ExecutorFunction, scan: FailureScan): 'pending' | 'settled' | undefined {
  const body = executor.body;
  if (!body) return;
  if (!ts.isBlock(body) && returnsThenable(body, scan.checker)) return 'pending';
  const pending: { node: Node; catchesFailure: boolean; settled: boolean }[] = [
    { node: body, catchesFailure: false, settled: false },
  ];
  let afterSettlement = false;
  for (let entry = pending.pop(); entry; entry = pending.pop()) {
    const { node, catchesFailure, settled } = entry;
    if (ts.isFunctionLike(node)) continue;
    const adopts =
      ts.isReturnStatement(node) && node.expression !== undefined && returnsThenable(node.expression, scan.checker);
    const raises =
      !catchesFailure &&
      (ts.isThrowStatement(node) ||
        (ts.isForOfStatement(node) && node.awaitModifier) ||
        (ts.isAwaitExpression(node) && !awaitsPlainDelay(node, scan.checker)));
    if (adopts || raises) {
      if (!settled) return 'pending';
      afterSettlement = true;
    }
    if (ts.isTryStatement(node) && node.catchClause) {
      const evaluated = forwardsToReject(node, scan);
      if (evaluated !== undefined) {
        pending.push({ node: node.tryBlock, catchesFailure: true, settled });
        const settles = evaluated.every((expression) => evaluatesSafely(expression, scan.checker));
        pending.push({ node: node.catchClause.block, catchesFailure, settled: settled || settles });
        // On a successful try path a finally can still fail before a subsequent resolve.
        if (node.finallyBlock) pending.push({ node: node.finallyBlock, catchesFailure, settled });
        continue;
      }
    }
    ts.forEachChild(node, (child) => {
      pending.push({ node: child, catchesFailure, settled });
    });
  }
  return afterSettlement ? 'settled' : undefined;
}

// A catch that calls reject first settles the outer promise on every failure in its try block, including from
// inside a loop, and anything the catch does afterwards runs once callers are already settled. An await before
// that call can fail first, so it does not forward; the returned expressions still run synchronously before it.
function forwardsToReject({ catchClause }: TryStatement, { reject, checker }: FailureScan): Expression[] | undefined {
  if (!catchClause || !reject) return;
  if (catchClause.variableDeclaration && !ts.isIdentifier(catchClause.variableDeclaration.name)) return;
  const evaluated = rejectsFirst(catchClause.block.statements, reject, checker);
  return evaluated?.some(containsAwait) ? undefined : evaluated;
}

function failureScan(executor: ExecutorFunction, checker: CheckerAdapter, writes: SourceWrites): FailureScan {
  const originalParameter = (index: number) => {
    const binding = executorParameter(executor, index, checker);
    return binding && !writes.bindings.has(binding) ? binding : undefined;
  };
  return {
    checker,
    resolve: originalParameter(0),
    reject: originalParameter(1),
  };
}

function primitiveValue(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(expression);
  return (
    ts.isStringLiteral(value) ||
    ts.isNumericLiteral(value) ||
    ts.isBigIntLiteral(value) ||
    ts.isNoSubstitutionTemplateLiteral(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword ||
    isUnshadowedGlobal(value, 'undefined', checker)
  );
}

function initializedIdentifier(value: Node, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(value)) return false;
  const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
  if (!declaration) return false;
  if (ts.isVariableDeclaration(declaration)) return ts.isCatchClause(declaration.parent);
  if (!ts.isParameter(declaration)) return false;
  const owner = declaration.parent;
  return 'body' in owner && !!owner.body && value.pos >= owner.body.pos && value.end <= owner.body.end;
}

// Error construction coerces its message to a string and can read properties on its options.
function evaluatesSafely(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(expression);
  if (primitiveValue(value, checker) || initializedIdentifier(value, checker)) return true;
  if (!ts.isNewExpression(value) || !isUnshadowedGlobal(unwrapExpression(value.expression), 'Error', checker))
    return false;
  const args = value.arguments ?? [];
  return args.length <= 1 && args.every((argument) => primitiveValue(argument, checker));
}

function settlesSafely(expression: Expression, scan: FailureScan): boolean {
  const call = unwrapExpression(expression);
  if (!ts.isCallExpression(call) || !call.arguments.every((argument) => evaluatesSafely(argument, scan.checker)))
    return false;
  return [scan.resolve, scan.reject].some((binding) => binding !== undefined && isCallTo(call, binding, scan.checker));
}

// Proves a statement cannot raise anything the outer promise would miss: it only settles with values that cannot
// throw, sits in a try whose catch rejects first, or nests such statements under safe conditions.
function forwardsEveryFailure(body: Node, scan: FailureScan): boolean {
  const pending = [body];
  const safe = (expression: Expression) => evaluatesSafely(expression, scan.checker);
  for (let node = pending.pop(); node; node = pending.pop()) {
    if (ts.isEmptyStatement(node)) continue;
    if (ts.isBlock(node)) {
      for (const child of node.statements) pending.push(child);
    } else if (ts.isExpressionStatement(node) || ts.isReturnStatement(node)) {
      if (node.expression && !settlesSafely(node.expression, scan)) return false;
    } else if (ts.isIfStatement(node)) {
      if (!safe(node.expression)) return false;
      pending.push(node.thenStatement);
      if (node.elseStatement) pending.push(node.elseStatement);
    } else if (ts.isTryStatement(node)) {
      const evaluated = forwardsToReject(node, scan);
      if (evaluated === undefined || !evaluated.every(safe)) return false;
      if (node.finallyBlock) pending.push(node.finallyBlock);
    } else return false;
  }
  return true;
}

function executorParametersAreSafe(executor: ExecutorFunction, checker: CheckerAdapter): boolean {
  const constructorArgumentCount = 2;
  // Promise supplies resolve and reject. Destructuring can fail before the body begins, and later defaults do run.
  return executor.parameters.every(
    (parameter, index) =>
      ts.isIdentifier(parameter.name) &&
      (index < constructorArgumentCount ||
        parameter.initializer === undefined ||
        primitiveValue(parameter.initializer, checker)),
  );
}

function executorForwardsEveryFailure(executor: ExecutorFunction, scan: FailureScan): boolean {
  const body = executor.body;
  if (!body) return true;
  return (
    executorParametersAreSafe(executor, scan.checker) &&
    (ts.isBlock(body) ? forwardsEveryFailure(body, scan) : settlesSafely(body, scan))
  );
}

function safeTimerDelay(expression: Expression | undefined, checker: CheckerAdapter): boolean {
  const delay = unwrapExpression(expression);
  return !delay || isUnshadowedGlobal(delay, 'undefined', checker) || numericDelay(delay, checker);
}

function definitelySettles(expression: Expression | undefined, scan: FailureScan): boolean {
  const call = unwrapExpression(expression);
  if (!call || !ts.isCallExpression(call) || !settlesSafely(call, scan)) return false;
  if (scan.reject && isCallTo(call, scan.reject, scan.checker)) return true;
  const value = unwrapExpression(call.arguments[0]);
  // A resolve call can adopt a pending thenable. Only a primitive proves immediate settlement.
  return !value || primitiveValue(value, scan.checker);
}

function timerSettles(expression: Expression | undefined, scan: FailureScan): boolean {
  const call = expression && unwrapExpression(expression);
  if (
    !call ||
    !ts.isCallExpression(call) ||
    call.arguments.length > 2 ||
    !isUnshadowedGlobal(unwrapExpression(call.expression), 'setTimeout', scan.checker) ||
    !safeTimerDelay(call.arguments[1], scan.checker)
  )
    return false;
  const callback = unwrapExpression(call.arguments[0]);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback)) || callback.parameters.length)
    return false;
  const body = callback.body;
  if (!ts.isBlock(body)) return definitelySettles(body, scan);
  const first = body.statements.find((statement) => !ts.isEmptyStatement(statement));
  return definitelySettles(immediateExpression(first), scan);
}

function immediateExpression(statement: Statement | undefined): Expression | undefined {
  if (statement && (ts.isExpressionStatement(statement) || ts.isReturnStatement(statement)))
    return statement.expression;
}

function timerSurvivesFailure(name: Node, statements: readonly Statement[], scan: FailureScan): boolean {
  const binding = scan.checker.getSymbolAtLocation(name);
  if (!binding) return false;
  const safeClears = new Set<Node>();
  for (const [index, statement] of statements.entries()) {
    if (!ts.isExpressionStatement(statement)) continue;
    const call = unwrapExpression(statement.expression);
    if (
      !ts.isCallExpression(call) ||
      call.arguments.length !== 1 ||
      !isUnshadowedGlobal(unwrapExpression(call.expression), 'clearTimeout', scan.checker)
    )
      continue;
    const handle = unwrapExpression(call.arguments[0]);
    // A cancellation reached through normal control flow can safely precede its settlement.
    if (ts.isIdentifier(handle) && definitelySettles(immediateExpression(statements[index + 1]), scan))
      safeClears.add(handle);
  }
  for (const statement of statements) {
    let handleEscapes = false;
    walkNodes(statement, (node) => {
      if (!ts.isIdentifier(node) || safeClears.has(node) || scan.checker.getSymbolAtLocation(node) !== binding) return;
      handleEscapes = true;
      return true;
    });
    if (handleEscapes) return false;
  }
  return true;
}

// Require the first executable statement to register the fallback. No callback or earlier code can
// fail before it is armed, and a statement on a rejection path cannot cancel it without settling.
function armsSettlingTimer(executor: ExecutorFunction, scan: FailureScan): boolean {
  const body = executor.body;
  if (!body || !ts.isBlock(body) || !executorParametersAreSafe(executor, scan.checker)) return false;
  const statements = body.statements.filter((statement) => !ts.isEmptyStatement(statement));
  const [first, ...remaining] = statements;
  if (!first) return false;
  if (ts.isExpressionStatement(first)) return timerSettles(first.expression, scan);
  if (!ts.isVariableStatement(first)) return false;
  const declarations = first.declarationList;
  if (declarations.declarations.length !== 1 || (declarations.flags & ts.NodeFlags.Using) !== 0) return false;
  const { name, initializer } = declarations.declarations[0];
  return ts.isIdentifier(name) && timerSettles(initializer, scan) && timerSurvivesFailure(name, remaining, scan);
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
    if (!definition) return;
    const writes = getSourceWrites(node.getSourceFile());
    const binding = checker.getSymbolAtLocation(constructor);
    if (writes.globalPromiseProperty || (binding && writes.bindings.has(binding))) return;
    const scan = failureScan(definition, checker, getSourceWrites(definition.getSourceFile()));
    const failure = classifyEscapingFailure(definition, scan);
    if (failure === 'settled') {
      return {
        executor,
        contextualReason: 'A failure after callers are settled can still reject the ignored executor promise.',
      };
    }
    if (!failure) {
      if (executorForwardsEveryFailure(definition, scan)) return;
      return {
        executor,
        contextualReason:
          'The executor has no unforwarded await or throw, so only an unexpected synchronous error would be lost.',
      };
    }
    if (!armsSettlingTimer(definition, scan)) return { executor };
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
