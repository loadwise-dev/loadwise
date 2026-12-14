import { ts } from '../shared/analysis/compiler.js';
import {
  forEachExecutedNode,
  isUnshadowedGlobal,
  staticMemberName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { testPathKind } from '../shared/analysis/execution-context.js';
import { moduleExport } from './child-process.js';
import type { RequireBindings } from './child-process.js';
import {
  insideNestedFunction,
  isIntervalCall,
  isUsingDeclaration,
  outermostWrapper,
  referenceKind,
  referencesTo,
} from './resource-leaks.js';
import { findingAt, isAccess, isVendoredOrGenerated } from './source-helpers.js';
import { walkNodes } from './walk.js';
import type {
  AwaitExpression,
  Block,
  CallExpression,
  Expression,
  FunctionExpression,
  ArrowFunction,
  Identifier,
  NewExpression,
  Node,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, Finding, TypeAdapter } from '../shared/types.js';

type TestCallback = (ArrowFunction | FunctionExpression) & { body: Block };
type Cleanup = 'kill' | 'close' | 'terminate' | 'clearInterval';
interface CleanupExecution {
  action: Node;
  waitRegions: Node[];
  catchOnly?: boolean;
  // Handed to code the rule does not know: enough to protect a later wait, not to report as the late cleanup.
  protectsOnly?: boolean;
}
type Registration = CallExpression | NewExpression | VariableDeclaration;

interface TestBody {
  callback: TestCallback;
  awaits: readonly AwaitExpression[];
}

interface ScanContext {
  checker: CheckerAdapter;
  bindings: RequireBindings;
  hasJest: () => boolean;
}

const testNames = new Set(['it', 'test', 'specify', 'fit']);
const testModules = new Set(['test', 'vitest', '@jest/globals', 'mocha', '@playwright/test', 'bun:test']);
const hookNames = new Set(['after', 'onTestFinished']);
const contextHookNames = new Set(['after', 'onTestFinished', 'onTestFailed']);
const eventMethods = new Set([
  'on',
  'once',
  'addListener',
  'prependListener',
  'prependOnceListener',
  'addEventListener',
]);
// A closure given to a timer runs on a schedule. `afterAll` registered inside a test is not that test's teardown.
const nonTeardownNames = new Set(['setTimeout', 'setInterval', 'setImmediate', 'afterAll']);
// Runners that do not run an `afterEach` registered inside a test as its teardown; Mocha does.
const noInTestAfterEachModules = new Set(['test', '@jest/globals', 'bun:test']);
const childProcessMembers = new Set(['spawn', 'fork', 'exec', 'execFile']);
const noHandoffMethods: ReadonlySet<string> = new Set();

function runnerName(expression: Expression, checker: CheckerAdapter, bindings: RequireBindings): string | undefined {
  if (ts.isIdentifier(expression) && isUnshadowedGlobal(expression, expression.text, checker)) {
    return expression.text;
  }
  const binding = moduleExport(expression, checker, bindings);
  if (binding?.module && testModules.has(binding.module)) {
    if (binding.exported === '*' && ts.isIdentifier(expression)) return expression.text;
    return binding.exported;
  }
}

function isTestCallback(node: Expression | undefined): node is TestCallback {
  return node !== undefined && (ts.isArrowFunction(node) || ts.isFunctionExpression(node)) && ts.isBlock(node.body);
}

function testCallback(
  call: CallExpression,
  checker: CheckerAdapter,
  bindings: RequireBindings,
): TestCallback | undefined {
  const callee = unwrapExpression(call.expression);
  const runner = isAccess(callee) && staticMemberName(callee) === 'only' ? unwrapExpression(callee.expression) : callee;
  const name = runnerName(runner, checker, bindings);
  if (!name || !testNames.has(name)) return;
  const last = unwrapExpression(call.arguments.at(-1));
  if (isTestCallback(last)) return last;
  // Jest's timeout and Vitest's legacy timeout/options overloads follow the callback.
  if (call.arguments.length !== 3) return;
  const middle = unwrapExpression(call.arguments[1]);
  if (isTestCallback(middle)) return middle;
}

// A test double written as an object literal listens to nothing, whatever its name.
function isObjectLiteralBinding(identifier: Identifier, checker: CheckerAdapter): boolean {
  const declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration)) return false;
  const initializer = unwrapExpression(declaration.initializer);
  return initializer !== undefined && ts.isObjectLiteralExpression(initializer);
}

function cleanupMethod(
  declaration: VariableDeclaration,
  checker: CheckerAdapter,
  bindings: RequireBindings,
): Cleanup | undefined {
  const initializer = unwrapExpression(declaration.initializer);
  if (!initializer || !ts.isIdentifier(declaration.name) || isUsingDeclaration(declaration)) return;
  if (!ts.isNewExpression(initializer) && !ts.isCallExpression(initializer)) return;
  const callee = unwrapExpression(initializer.expression);
  const binding = moduleExport(callee, checker, bindings);
  if (ts.isNewExpression(initializer)) {
    if (
      (binding?.module === 'worker_threads' && binding.exported === 'Worker') ||
      isUnshadowedGlobal(callee, 'Worker', checker)
    )
      return 'terminate';
    return;
  }
  if (binding?.module === 'child_process' && childProcessMembers.has(binding.exported ?? '')) return 'kill';
  if ((binding?.module === 'fs' || binding?.module === 'chokidar') && binding.exported === 'watch') return 'close';
  if (isIntervalCall(initializer, checker)) return 'clearInterval';
  if (!isAccess(callee) || staticMemberName(callee) !== 'listen') return;
  const receiver = unwrapExpression(callee.expression);
  if (ts.isIdentifier(receiver) && receiver.text === 'app' && !isObjectLiteralBinding(receiver, checker))
    return 'close';
  if (ts.isCallExpression(receiver)) {
    const factory = moduleExport(receiver.expression, checker, bindings);
    if (factory?.module === 'http' && factory.exported === 'createServer') return 'close';
  }
}

function releaseCall(
  reference: Identifier,
  method: Cleanup,
  checker: CheckerAdapter,
  bindings: RequireBindings,
): CallExpression | undefined {
  const receiver = outermostWrapper(reference);
  const access = receiver.parent;
  if (method === 'clearInterval') {
    if (!ts.isCallExpression(access) || access.arguments[0] !== receiver) return;
    const callee = unwrapExpression(access.expression);
    const binding = moduleExport(callee, checker, bindings);
    if (
      isUnshadowedGlobal(callee, method, checker) ||
      (binding?.module === 'timers' && binding.exported === method) ||
      (ts.isPropertyAccessExpression(callee) &&
        callee.name.text === method &&
        (isUnshadowedGlobal(callee.expression, 'globalThis', checker) ||
          isUnshadowedGlobal(callee.expression, 'window', checker)))
    )
      return access;
    return;
  }
  if (
    (!ts.isPropertyAccessExpression(access) && !ts.isElementAccessExpression(access)) ||
    access.expression !== receiver ||
    staticMemberName(access) !== method
  )
    return;
  const callee = outermostWrapper(access);
  const call = callee.parent;
  if (ts.isCallExpression(call) && call.expression === callee) return call;
}

// `async ({ onTestFinished }) => {}` takes the hook straight out of the test context.
function isDestructuredContextHook(callee: Expression, callback: TestCallback, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(callee)) return false;
  const declaration = checker.getSymbolAtLocation(callee)?.valueDeclaration;
  if (!declaration || !ts.isBindingElement(declaration) || declaration.parent.parent !== callback.parameters[0])
    return false;
  const member = declaration.propertyName ?? declaration.name;
  return ts.isIdentifier(member) && contextHookNames.has(member.text);
}

function isCleanupHook(
  call: CallExpression,
  callback: TestCallback,
  checker: CheckerAdapter,
  bindings: RequireBindings,
): boolean {
  const callee = unwrapExpression(call.expression);
  if (ts.isPropertyAccessExpression(callee)) {
    const receiver = unwrapExpression(callee.expression);
    const name = runnerName(receiver, checker, bindings);
    const context = callback.parameters[0];
    if (ts.isIdentifier(receiver) && context && checker.getSymbolAtLocation(receiver)?.valueDeclaration === context) {
      return contextHookNames.has(callee.name.text);
    }
    if (name && testNames.has(name)) return hookNames.has(callee.name.text);
  }
  if (isDestructuredContextHook(callee, callback, checker)) return true;
  const name = runnerName(callee, checker, bindings);
  return name !== undefined && hookNames.has(name);
}

function contains(ancestor: Node, descendant: Node): boolean {
  return ancestor.pos <= descendant.pos && ancestor.end >= descendant.end;
}

// The call or `using` declaration that takes a closure, possibly inside an object or array literal.
function closureRegistration(closure: Node): Registration | undefined {
  let value = outermostWrapper(closure);
  while (
    ts.isObjectLiteralExpression(value.parent) ||
    ts.isArrayLiteralExpression(value.parent) ||
    ts.isPropertyAssignment(value.parent)
  )
    value = outermostWrapper(value.parent);
  const owner = value.parent;
  if (ts.isCallExpression(owner) || ts.isNewExpression(owner)) {
    return owner.arguments?.some((argument) => argument === value) ? owner : undefined;
  }
  if (ts.isVariableDeclaration(owner) && isUsingDeclaration(owner)) return owner;
}

function usesJest(sourceFile: SourceFile, checker: CheckerAdapter): boolean {
  let found = false;
  walkNodes(sourceFile, (node) => {
    if (ts.isImportDeclaration(node) && ts.isStringLiteral(node.moduleSpecifier))
      found ||= node.moduleSpecifier.text === '@jest/globals';
    if (ts.isPropertyAccessExpression(node)) found ||= isUnshadowedGlobal(node.expression, 'jest', checker);
    return found;
  });
  return found;
}

function isIgnoredAfterEach(
  call: CallExpression,
  checker: CheckerAdapter,
  bindings: RequireBindings,
  hasJest: () => boolean,
): boolean {
  const callee = unwrapExpression(call.expression);
  const name = isAccess(callee) ? staticMemberName(callee) : runnerName(callee, checker, bindings);
  if (name !== 'afterEach') return false;
  const owner = isAccess(callee) ? unwrapExpression(callee.expression) : callee;
  const module = moduleExport(owner, checker, bindings)?.module;
  if (module !== undefined && noInTestAfterEachModules.has(module)) return true;
  // A member named `afterEach` on anything but a runner is a local registrar, which `jest` says nothing about.
  if (isAccess(callee) && !testNames.has(runnerName(owner, checker, bindings) ?? '')) return false;
  return hasJest();
}

function runsOutsideTeardown(
  registration: Registration,
  checker: CheckerAdapter,
  bindings: RequireBindings,
  hasJest: () => boolean,
): boolean {
  if (!ts.isCallExpression(registration)) return false;
  if (isIgnoredAfterEach(registration, checker, bindings, hasJest)) return true;
  const callee = unwrapExpression(registration.expression);
  if (ts.isIdentifier(callee)) return nonTeardownNames.has(callee.text);
  if (!isAccess(callee)) return false;
  const member = staticMemberName(callee);
  return member !== undefined && (eventMethods.has(member) || nonTeardownNames.has(member));
}

function releaseExecution(
  call: CallExpression,
  callback: TestCallback,
  checker: CheckerAdapter,
  bindings: RequireBindings,
  hasJest: () => boolean,
): CleanupExecution | undefined {
  const waitRegions: Node[] = [];
  let catchOnly = false;
  const closures: Node[] = [];
  for (
    let child: Node = call, parent = child.parent;
    parent && parent !== callback;
    child = parent, parent = parent.parent
  ) {
    if (ts.isTryStatement(parent) && parent.catchClause === child) {
      catchOnly = true;
      waitRegions.push(parent.tryBlock);
    }
    if (ts.isTryStatement(parent) && parent.finallyBlock === child) {
      waitRegions.push(parent.tryBlock);
      if (parent.catchClause) waitRegions.push(parent.catchClause);
    }
    if (ts.isFunctionLike(parent)) closures.push(parent);
  }
  if (closures.length === 0) return { action: call, waitRegions, catchOnly };
  const registrations = closures.map(closureRegistration);
  const registration = registrations.at(-1);
  if (!registration) return;
  const isHook = ts.isCallExpression(registration) && isCleanupHook(registration, callback, checker, bindings);
  if (
    !isHook &&
    registrations.some((candidate) => candidate && runsOutsideTeardown(candidate, checker, bindings, hasJest))
  )
    return;
  return { action: registration, waitRegions: [], protectsOnly: !isHook };
}

function containsOwnStatement(body: Node, matches: (node: Node) => boolean): boolean {
  let found = false;
  walkNodes(body, (node) => {
    if (matches(node) && !insideNestedFunction(node, body)) found = true;
  });
  return found;
}

function isSafeLiteralValue(expression: Expression): boolean {
  const inner = unwrapExpression(expression);
  if (
    ts.isLiteralExpression(inner) ||
    inner.kind === ts.SyntaxKind.TrueKeyword ||
    inner.kind === ts.SyntaxKind.FalseKeyword ||
    inner.kind === ts.SyntaxKind.NullKeyword ||
    (ts.isIdentifier(inner) && inner.text === 'undefined')
  )
    return true;
  if (
    ts.isPrefixUnaryExpression(inner) &&
    (inner.operator === ts.SyntaxKind.MinusToken || inner.operator === ts.SyntaxKind.PlusToken)
  )
    return ts.isNumericLiteral(inner.operand);
  return false;
}

function isSafeLiteralHandler(argument: Expression | undefined): boolean {
  const fn = argument && unwrapExpression(argument);
  if (!fn || (!ts.isArrowFunction(fn) && !ts.isFunctionExpression(fn))) return false;
  // Plain identifier parameters bind without evaluating anything; initializers, destructuring and rest could throw.
  if (
    fn.parameters.some(
      (parameter) => !ts.isIdentifier(parameter.name) || parameter.initializer || parameter.dotDotDotToken,
    )
  )
    return false;
  if (fn.asteriskToken || fn.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)) return false;
  if (!ts.isBlock(fn.body)) return isSafeLiteralValue(fn.body);
  return fn.body.statements.every(
    (statement) =>
      ts.isEmptyStatement(statement) ||
      (ts.isReturnStatement(statement) && (!statement.expression || isSafeLiteralValue(statement.expression))),
  );
}

function isNativePromiseType(type: TypeAdapter): boolean {
  if (type.isUnion()) return Boolean(type.types?.length && type.types.every(isNativePromiseType));
  const symbol = type.getSymbol() ?? type.aliasSymbol;
  return (
    symbol?.name === 'Promise' &&
    Boolean(symbol.declarations?.some((decl: Node) => decl.getSourceFile().isDeclarationFile))
  );
}

function isSafeSettledArgument(argument: Expression, checker: CheckerAdapter): boolean {
  const unwrapped = unwrapExpression(argument);
  if (ts.isArrayLiteralExpression(unwrapped)) {
    return unwrapped.elements.every((element) => {
      if (ts.isSpreadElement(element)) return false;
      const item = unwrapExpression(element);
      return ts.isIdentifier(item) || isSafeLiteralValue(item);
    });
  }
  if (!ts.isIdentifier(unwrapped)) return false;
  const symbolName = checker.getTypeAtLocation(unwrapped).getSymbol()?.name;
  return symbolName === 'Array' || symbolName === 'ReadonlyArray';
}

// `await ready().catch(handler)`, `await Promise.allSettled([p1, p2])`, or a native `promise.then(ok, err)`
// with non-throwing literal-return handlers does not reject.
function catchesOwnRejection(awaited: AwaitExpression, checker: CheckerAdapter): boolean {
  const call = unwrapExpression(awaited.expression);
  if (!ts.isCallExpression(call)) return false;
  const callee = unwrapExpression(call.expression);
  if (!isAccess(callee)) return false;
  const method = staticMemberName(callee);
  if (method === 'allSettled') {
    return (
      call.arguments.length === 1 &&
      isUnshadowedGlobal(callee.expression, 'Promise', checker) &&
      isSafeSettledArgument(call.arguments[0], checker)
    );
  }
  if (method === 'then') {
    return (
      call.arguments.length >= 2 &&
      isNativePromiseType(checker.getTypeAtLocation(callee.expression)) &&
      isSafeLiteralHandler(call.arguments[0]) &&
      isSafeLiteralHandler(call.arguments[1])
    );
  }
  if (method !== 'catch') return false;
  const handler = unwrapExpression(call.arguments[0]);
  if (!handler) return false;
  if (!ts.isArrowFunction(handler) && !ts.isFunctionExpression(handler)) return true;
  return !containsOwnStatement(handler.body, ts.isThrowStatement);
}

// A jump only skips the release if the loop, switch or label it leaves contains the release.
function skipsRelease(node: Node, release: Node): boolean {
  if (ts.isReturnStatement(node) || ts.isThrowStatement(node)) return true;
  if (!ts.isBreakStatement(node) && !ts.isContinueStatement(node)) return false;
  const target = ts.findAncestor(node.parent, (parent) =>
    node.label
      ? ts.isLabeledStatement(parent) && parent.label.text === node.label.text
      : ts.isIterationStatement(parent, false) || (ts.isBreakStatement(node) && ts.isSwitchStatement(parent)),
  );
  return !!target && contains(target, release);
}

// True when a rejection is handled and execution still reaches the release.
function rejectionReaches(awaited: AwaitExpression, release: Node, checker: CheckerAdapter): boolean {
  if (catchesOwnRejection(awaited, checker)) return true;
  for (let child: Node = awaited, parent = child.parent; parent; child = parent, parent = parent.parent) {
    if (!ts.isTryStatement(parent) || parent.tryBlock !== child || !parent.catchClause) continue;
    const leaves = (node: Node) => skipsRelease(node, release);
    if (release.getStart() >= parent.end && !containsOwnStatement(parent.catchClause.block, leaves)) return true;
  }
  return false;
}

function cleanupAfterAwait(
  declaration: VariableDeclaration,
  method: Cleanup,
  { callback, awaits }: TestBody,
  { checker, bindings, hasJest }: ScanContext,
): Node | undefined {
  const waitsAfterCreation = awaits.filter((awaited) => awaited.pos >= declaration.end);
  if (waitsAfterCreation.length === 0) return;
  const methods = new Set([method]);
  const releases: CleanupExecution[] = [];
  for (const reference of referencesTo(declaration, callback.body, checker)) {
    const call = releaseCall(reference, method, checker, bindings);
    if (!call) {
      if (referenceKind(reference, callback.body, methods, noHandoffMethods) === 'handoff') return;
      continue;
    }
    const release = releaseExecution(call, callback, checker, bindings, hasJest);
    if (release) releases.push(release);
  }
  for (const awaited of waitsAfterCreation) {
    const hasProtectedCleanup = releases.some(
      ({ action, waitRegions, catchOnly }) =>
        (!catchOnly && action.end <= awaited.end) || waitRegions.some((region) => contains(region, awaited)),
    );
    if (hasProtectedCleanup) continue;
    const late = releases.find(
      ({ action, protectsOnly }) =>
        !protectsOnly && action.getStart() >= awaited.end && !rejectionReaches(awaited, action, checker),
    );
    if (late) return late.action;
  }
}

function checkTestCleanupAfterAwait(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  const kind = testPathKind(file);
  if (kind !== 'test-file' && kind !== 'test-directory' && kind !== 'e2e') return [];
  if (isVendoredOrGenerated(sourceFile, file)) return [];
  if (!/\bawait\b/.test(sourceFile.text)) return [];
  const findings: Finding[] = [];
  const callbacks = new Set<TestCallback>();
  const bindings: RequireBindings = new Map();
  let cachedUsesJest: boolean | undefined;
  const hasJest = () => (cachedUsesJest ??= usesJest(sourceFile, checker));
  // A describe callback holds tests but does not execute their bodies.
  walkNodes(sourceFile, (container) => {
    if (!ts.isCallExpression(container)) return;
    const callback = testCallback(container, checker, bindings);
    if (callback) callbacks.add(callback);
  });
  for (const callback of callbacks) {
    const awaits: AwaitExpression[] = [];
    const declarations: VariableDeclaration[] = [];
    forEachExecutedNode(callback.body, (node) => {
      if (insideNestedFunction(node, callback.body)) return;
      if (ts.isAwaitExpression(node)) awaits.push(node);
      if (ts.isVariableDeclaration(node)) declarations.push(node);
    });
    for (const declaration of declarations) {
      const method = cleanupMethod(declaration, checker, bindings);
      if (!method) continue;
      const cleanup = cleanupAfterAwait(declaration, method, { callback, awaits }, { checker, bindings, hasJest });
      if (!cleanup) continue;
      findings.push(
        findingAt(
          sourceFile,
          file,
          cleanup,
          'test-cleanup-after-await',
          `The test only cleans up \`${declaration.name.getText(sourceFile)}\` after an await. A rejection can leave it running. Register cleanup before awaiting or use a finally block.`,
        ),
      );
    }
  }
  return findings;
}

export { checkTestCleanupAfterAwait };
