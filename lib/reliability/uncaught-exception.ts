// `process.on('uncaughtException', handler)` where the handler only logs. Node keeps running after such a handler, but
// the process is in an unknown state (half-written data, leaked handles), so the handler has to end the process.
import { isDefaultLibrary, ts } from '../shared/analysis/compiler.js';
import { walkNodes } from './walk.js';
import { isIgnoredSource, within } from './source-helpers.js';
import {
  isUnshadowedGlobal,
  resolveImportedBinding,
  staticFalsy,
  staticMemberName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, Finding } from '../shared/types.js';
import type { BinaryExpression, CallExpression, Expression, Identifier, Node, SourceFile, Statement } from 'typescript';
import { isAsyncFunction } from '../shared/analysis/ast-helpers.js';

const listenerMethods = new Set(['on', 'once', 'addListener', 'prependListener', 'prependOnceListener']);
// Words that name a call ending the process or starting its shutdown (`process.exit`, `gracefulShutdown`,
// `server.close`). Whole words only, so `reportCrash`, `recordStopwatch` or `element.closest` do not count.
const shutdownWords = new Set(['exit', 'shutdown', 'terminate', 'abort', 'kill', 'stop', 'close', 'destroy']);
// Splits `gracefulShutdown`, `EXIT_NOW` or `#shutdown` into their words.
const nameWordBoundary = /(?<=[a-z0-9])(?=[A-Z])|(?<=[A-Z])(?=[A-Z][a-z])|[_$#]+/;
const promiseReactionName = /^(?:then|catch|finally)$/;
const timerCallName = /^set(?:Timeout|Interval|Immediate)$/;
// Callbacks handed to these run after the surrounding try block has finished, so an enclosing catch cannot see them.
const deferredCallName = /^(?:setTimeout|setInterval|setImmediate|nextTick|queueMicrotask|then|catch|finally|on|once)$/;

// The `process` module bound by an import or require: `import proc from 'node:process'`, `import * as proc`, or
// `const proc = require('process')`. Any import from the module named `process` is also taken as the module.
function isProcessModule(identifier: Identifier, checker: CheckerAdapter): boolean {
  const binding = resolveImportedBinding(identifier, checker);
  return (
    binding?.module === 'process' &&
    (binding.exported === '*' || binding.exported === 'default' || identifier.text === 'process')
  );
}

// The Node `process`: the global from the Node typings or the `process` module. A local variable of that name is some
// other object.
function isProcessReference(node: Node, checker: CheckerAdapter): boolean {
  const expression = unwrapExpression(node);
  if (!ts.isIdentifier(expression)) return false;
  return isUnshadowedGlobal(expression, 'process', checker) || isProcessModule(expression, checker);
}

function isProcessListenerCall(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  const method = staticMemberName(callee);
  const event = unwrapExpression(call.arguments.at(0));
  return (
    method !== undefined &&
    listenerMethods.has(method) &&
    event !== undefined &&
    ts.isStringLiteralLike(event) &&
    event.text === 'uncaughtException' &&
    isProcessReference(callee.expression, checker)
  );
}

function isExitCodeAssignment(node: Node, checker: CheckerAdapter): node is BinaryExpression {
  if (!ts.isBinaryExpression(node) || node.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
  const target = unwrapExpression(node.left);
  return (
    (ts.isPropertyAccessExpression(target) || ts.isElementAccessExpression(target)) &&
    staticMemberName(target) === 'exitCode' &&
    isProcessReference(target.expression, checker)
  );
}

// Assigning `undefined`, `void 0` or `null` clears the exit status instead of setting one.
function clearsExitCode(assignment: BinaryExpression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(assignment.right);
  return (
    value.kind === ts.SyntaxKind.NullKeyword ||
    ts.isVoidExpression(value) ||
    isUnshadowedGlobal(value, 'undefined', checker)
  );
}

function calleeName(call: CallExpression): string | undefined {
  const callee = unwrapExpression(call.expression);
  if (ts.isIdentifier(callee)) return callee.text;
  // `this.#shutdown()` names its method with a private identifier.
  return ts.isPropertyAccessExpression(callee) ? callee.name.text : staticMemberName(callee);
}

// `exit(1)` after `import { exit as quit } from 'node:process'` names the process export, whatever the local name.
function processExport(call: CallExpression, checker: CheckerAdapter): string | undefined {
  const callee = unwrapExpression(call.expression);
  const binding = ts.isIdentifier(callee) ? resolveImportedBinding(callee, checker) : undefined;
  return binding?.module === 'process' ? binding.exported : undefined;
}

// The lowercased words of a name, plus each adjacent pair joined: `shutDown` and `SHUT_DOWN` split one word in two.
function nameWords(name: string): string[] {
  const words = name.split(nameWordBoundary).map((word) => word.toLowerCase());
  const joinedPairs = words.slice(1).map((word, index) => words[index] + word);
  return [...words, ...joinedPairs];
}

function isShutdownCall(call: CallExpression, checker: CheckerAdapter): boolean {
  const name = processExport(call, checker) ?? calleeName(call);
  // Cancelling an individual operation does not initiate process shutdown.
  const callee = unwrapExpression(call.expression);
  if (name === 'abort' && (ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee))) {
    const receiver = unwrapExpression(callee.expression);
    if (ts.isNewExpression(receiver) && isUnshadowedGlobal(receiver.expression, 'AbortController', checker))
      return false;
    const type = checker.getTypeAtLocation(receiver).getSymbol();
    if (
      type?.name === 'AbortController' &&
      type.declarations?.some((declaration) => isDefaultLibrary(checker, declaration.getSourceFile()))
    )
      return false;
  }
  return (
    name !== undefined && (name.toLowerCase() === 'crash' || nameWords(name).some((word) => shutdownWords.has(word)))
  );
}

// A function written inside the handler runs only when called or handed to a call (a scheduled shutdown such as
// `setTimeout(() => process.exit(1))`); one that is merely declared or stored does not end the process.
function isDormantFunction(node: Node): boolean {
  if (!ts.isFunctionLike(node)) return false;
  let parent = node.parent;
  // `(() => { ... })()` wraps the function in parentheses before the call.
  while (ts.isParenthesizedExpression(parent)) parent = parent.parent;
  return !ts.isCallExpression(parent) && !ts.isNewExpression(parent);
}

// Only the callback positions of a deferring call; later arguments such as `setTimeout(callback, delay, data)` are data.
function callbackArguments(call: CallExpression, name: string): readonly Expression[] {
  if (name === 'then') return call.arguments.slice(0, 2);
  if (name === 'on' || name === 'once') return call.arguments.slice(1, 2);
  return call.arguments.slice(0, 1);
}

// Preserve existing dot-call handling. Newly recognized bracket calls need evidence that the member is a Promise method.
function deferredCallbackName(call: CallExpression, checker: CheckerAdapter): string | undefined {
  const name = calleeName(call);
  if (name === undefined || !deferredCallName.test(name)) return;
  const callee = unwrapExpression(call.expression);
  if (!ts.isElementAccessExpression(callee) || !promiseReactionName.test(name)) return name;

  const member = checker.getTypeAtLocation(callee.expression).getProperty(name);
  if (
    member?.declarations?.some((declaration) => {
      const owner = declaration.parent;
      return (
        ts.isInterfaceDeclaration(owner) &&
        owner.name.text === 'Promise' &&
        isDefaultLibrary(checker, declaration.getSourceFile())
      );
    })
  )
    return name;
}

// A Promise executor's throw becomes a rejection instead of leaving the handler.
function isPromiseExecutor(node: Node, checker: CheckerAdapter): boolean {
  if (!ts.isFunctionLike(node) || !ts.isNewExpression(node.parent)) return false;
  const constructor = unwrapExpression(node.parent.expression);
  if (isUnshadowedGlobal(constructor, 'Promise', checker)) return true;
  const binding = resolveImportedBinding(constructor, checker);
  return binding?.module === 'bluebird' && (binding.exported === 'default' || binding.exported === '*');
}

// A conditional return leaves a path for the original throw to escape the handler.
function finallyReturns(statement: Statement | undefined, checker: CheckerAdapter): boolean {
  if (!statement) return false;
  if (ts.isReturnStatement(statement)) return true;
  if (ts.isBlock(statement)) return statement.statements.some((child) => finallyReturns(child, checker));
  if (!ts.isIfStatement(statement)) return false;
  if (staticFalsy(statement.expression, checker)) return finallyReturns(statement.elseStatement, checker);
  return (
    finallyReturns(statement.thenStatement, checker) &&
    (isTruthyLiteral(statement.expression, checker) || finallyReturns(statement.elseStatement, checker))
  );
}

// A `let` or `var` may have been reassigned, so its initializer is not trustworthy.
function isMutableVariable(declaration: Node | undefined): boolean {
  return (
    declaration !== undefined &&
    ts.isVariableDeclaration(declaration) &&
    // The native compiler has no getCombinedNodeFlags; a const declaration's list carries the flag.
    !(ts.isVariableDeclarationList(declaration.parent) && declaration.parent.flags & ts.NodeFlags.Const)
  );
}

function functionOf(declaration: Node | undefined): Node | undefined {
  if (!declaration || declaration.getSourceFile().isDeclarationFile) return;
  if (ts.isFunctionDeclaration(declaration) || ts.isMethodDeclaration(declaration)) return declaration;
  const initializer =
    ts.isVariableDeclaration(declaration) || ts.isPropertyAssignment(declaration) ? declaration.initializer : undefined;
  return initializer && (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer))
    ? initializer
    : undefined;
}

// The function a call invokes when it is written inside the handler, so a helper that rethrows is read at its call site.
function localFunction(expression: Expression, handler: Node, checker: CheckerAdapter): Node | undefined {
  const callee = unwrapExpression(expression);
  if (!ts.isIdentifier(callee)) return;
  const declaration = checker.getSymbolAtLocation(callee)?.valueDeclaration;
  if (isMutableVariable(declaration)) return;
  const target = functionOf(declaration);
  return target && within(target, handler) ? target : undefined;
}

// `-1` parses as a sign applied to a literal. A plus sign on a BigInt throws, so it yields no value.
function isSignedNumberLiteral(value: Node): boolean {
  if (!ts.isPrefixUnaryExpression(value)) return false;
  if (value.operator === ts.SyntaxKind.MinusToken)
    return ts.isNumericLiteral(value.operand) || ts.isBigIntLiteral(value.operand);
  return value.operator === ts.SyntaxKind.PlusToken && ts.isNumericLiteral(value.operand);
}

function isNonNullishLiteral(value: Node): boolean {
  return (
    isSignedNumberLiteral(value) ||
    ts.isStringLiteralLike(value) ||
    ts.isNumericLiteral(value) ||
    ts.isBigIntLiteral(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword
  );
}

function isTruthyLiteral(value: Expression, checker: CheckerAdapter): boolean {
  const literal = unwrapExpression(value);
  return isNonNullishLiteral(literal) && !staticFalsy(literal, checker);
}

// Only prune branches whose condition is statically known, and always visit the condition itself.
function skipsExitCodeOperand(node: Node, checker: CheckerAdapter): boolean {
  const parent = node.parent;
  if (ts.isConditionalExpression(parent)) {
    return (
      (node === parent.whenTrue && staticFalsy(parent.condition, checker)) ||
      (node === parent.whenFalse && isTruthyLiteral(parent.condition, checker))
    );
  }
  if (!ts.isBinaryExpression(parent) || parent.right !== node) return false;
  const left = unwrapExpression(parent.left);
  return (
    (parent.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken && staticFalsy(left, checker)) ||
    (parent.operatorToken.kind === ts.SyntaxKind.BarBarToken && isTruthyLiteral(left, checker)) ||
    (parent.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken && isNonNullishLiteral(left))
  );
}

// Promise.resolve of a primitive is already fulfilled. Objects may require thenable assimilation.
function isFulfilledPromiseReaction(call: CallExpression, checker: CheckerAdapter): boolean {
  const then = unwrapExpression(call.expression);
  if (call.arguments.length !== 1 || (!ts.isPropertyAccessExpression(then) && !ts.isElementAccessExpression(then)))
    return false;
  if (staticMemberName(then) !== 'then') return false;
  const receiver = unwrapExpression(then.expression);
  if (!ts.isCallExpression(receiver) || receiver.arguments.length > 1) return false;
  const resolve = unwrapExpression(receiver.expression);
  if (!ts.isPropertyAccessExpression(resolve) && !ts.isElementAccessExpression(resolve)) return false;
  if (
    staticMemberName(resolve) !== 'resolve' ||
    !isUnshadowedGlobal(unwrapExpression(resolve.expression), 'Promise', checker)
  )
    return false;
  const value = unwrapExpression(receiver.arguments[0]);
  return (
    value === undefined ||
    isNonNullishLiteral(value) ||
    value.kind === ts.SyntaxKind.NullKeyword ||
    isUnshadowedGlobal(value, 'undefined', checker)
  );
}

// A throw counts only when it leaves the handler, so one inside a `try` that has a `catch`, whose `finally` returns, or
// inside a promise callback is not evidence. The last write to `process.exitCode` decides whether an exit status stays.
function endsOrRethrows(handler: Node, checker: CheckerAdapter): boolean | undefined {
  let ends = false;
  let exitCodeRetained = false;
  const visitedSwallowedHelpers = new Set<Node>();
  const visitedEscapingHelpers = new Set<Node>();
  const pendingMicrotasks: {
    callback: Node;
    callSites: readonly CallExpression[];
    inExitCodeValue: boolean;
    swallowed: boolean;
    runsLater: boolean;
  }[] = [];
  // A timer, an unmodeled callback or code resumed after `await` behind queued work may run after the whole queue, so
  // an exit status it sets can outlast a queued clear that is replayed after it.
  let runsLater = false;
  let scheduler: string | undefined;
  let setsStatusLater = false;
  let drainingQueue = false;
  let queueClearsStatus = false;
  // The source span bounds the cost of modeling repeated nested registrations without capping shallow siblings at a fixed width.
  const nestedMicrotaskBudget = handler.end - handler.pos;
  let nestedMicrotasks = 0;
  let queueComplete = true;
  let microtaskCallSites: readonly CallExpression[] = [];
  const queuedCallbackKind = (call: CallExpression): 'microtask' | 'promise' | undefined => {
    if (isUnshadowedGlobal(unwrapExpression(call.expression), 'queueMicrotask', checker)) return 'microtask';
    if (isFulfilledPromiseReaction(call, checker)) return 'promise';
  };
  const enqueueMicrotask = (call: CallExpression, inExitCodeValue: boolean, swallowed: boolean): void => {
    const argument = unwrapExpression(call.arguments[0]);
    if (argument === undefined || microtaskCallSites.includes(call)) return;
    const callback = ts.isFunctionLike(argument) ? argument : localFunction(argument, handler, checker);
    if (callback === undefined) return;
    if (microtaskCallSites.length > 0) {
      if (nestedMicrotasks >= nestedMicrotaskBudget) {
        queueComplete = false;
        return;
      }
      nestedMicrotasks++;
    }
    const callSites = [...microtaskCallSites, call];
    pendingMicrotasks.push({ callback, callSites, inExitCodeValue, swallowed, runsLater });
  };
  // Lateness gained inside a function, by being scheduled or by awaiting, ends with that function.
  const withinFunction = (scheduledBy: string | undefined, walk: () => void): void => {
    const callerRunsLater = runsLater;
    const callerScheduler = scheduler;
    if (scheduledBy !== undefined) {
      scheduler = scheduledBy;
      // `nextTick` runs before queued microtasks unless a microtask registers it.
      runsLater ||= scheduledBy !== 'nextTick' || drainingQueue;
    }
    walk();
    runsLater = callerRunsLater;
    scheduler = callerScheduler;
  };
  const recordExitCodeWrite = (assignment: BinaryExpression): void => {
    exitCodeRetained = !clearsExitCode(assignment, checker);
    if (exitCodeRetained) setsStatusLater ||= runsLater;
    else if (drainingQueue) {
      queueClearsStatus = true;
      // A timer registered from the queue fires after the earlier ones, so its clear replaces their status.
      if (timerCallName.test(scheduler ?? '')) setsStatusLater = false;
    }
  };
  const visitChildren = (node: Node, swallowed: boolean, inExitCodeValue = false): void => {
    ts.forEachChild(node, (child) => {
      const callbackName =
        ts.isFunctionLike(child) && ts.isCallExpression(child.parent)
          ? deferredCallbackName(child.parent, checker)
          : undefined;
      // The registered inline function is evaluated now but its body only runs from the queue.
      if (
        ts.isCallExpression(node) &&
        node.arguments[0] === child &&
        queuedCallbackKind(node) !== undefined &&
        ts.isFunctionLike(unwrapExpression(node.arguments[0]))
      )
        return;
      const walk = (): void =>
        visit(
          child,
          isPromiseExecutor(child, checker) ||
            promiseReactionName.test(callbackName ?? '') ||
            isAsyncFunction(child) ||
            (swallowed && callbackName === undefined),
          inExitCodeValue,
        );
      if (ts.isFunctionLike(child)) withinFunction(callbackName, walk);
      else walk();
    });
  };
  const visitHelper = (helper: Node, swallowed: boolean, inExitCodeValue = false, scheduledBy?: string): void => {
    const helperSwallowsThrows = swallowed || isAsyncFunction(helper);
    const visitedHelpers = helperSwallowsThrows ? visitedSwallowedHelpers : visitedEscapingHelpers;
    if (visitedHelpers.has(helper)) return;
    visitedHelpers.add(helper);
    withinFunction(scheduledBy, () => visitChildren(helper, helperSwallowsThrows, inExitCodeValue));
  };
  const visitScheduledHelpers = (call: CallExpression, inExitCodeValue: boolean): void => {
    const queuedKind = queuedCallbackKind(call);
    if (queuedKind !== undefined) {
      enqueueMicrotask(call, inExitCodeValue, queuedKind === 'promise');
      return;
    }
    const name = deferredCallbackName(call, checker);
    if (name === undefined) return;
    // A named function handed to a scheduler runs later, like an inline callback.
    for (const argument of callbackArguments(call, name)) {
      const scheduled = localFunction(argument, handler, checker);
      if (scheduled) visitHelper(scheduled, promiseReactionName.test(name), inExitCodeValue, name);
    }
  };
  const visit = (node: Node, swallowed: boolean, inExitCodeValue = false): void => {
    if (ends || isDormantFunction(node) || (inExitCodeValue && skipsExitCodeOperand(node, checker))) return;
    if (ts.isThrowStatement(node) && !swallowed) ends = true;
    else if (isExitCodeAssignment(node, checker)) {
      visit(node.right, swallowed, true);
      if (!ends) recordExitCodeWrite(node);
    } else if (ts.isCallExpression(node) && isShutdownCall(node, checker)) ends = true;
    else if (ts.isTryStatement(node)) {
      const cancelsThrow = finallyReturns(node.finallyBlock, checker);
      visit(node.tryBlock, swallowed || cancelsThrow || node.catchClause !== undefined, inExitCodeValue);
      if (node.catchClause) visit(node.catchClause, swallowed || cancelsThrow, inExitCodeValue);
      if (node.finallyBlock) visit(node.finallyBlock, swallowed, inExitCodeValue);
    } else {
      if (ts.isCallExpression(node)) visitScheduledHelpers(node, inExitCodeValue);
      visitChildren(node, swallowed, inExitCodeValue);
      if (ts.isAwaitExpression(node)) runsLater ||= pendingMicrotasks.length > 0 || scheduler !== undefined;
      if (!ends && ts.isCallExpression(node)) {
        const callee = localFunction(node.expression, handler, checker);
        if (callee) visitHelper(callee, swallowed, inExitCodeValue);
      }
    }
  };
  // An async function turns a throw into a rejected promise instead of letting it escape.
  visitChildren(handler, isAsyncFunction(handler));
  // Queued microtasks run after the handler's synchronous writes, in the order they were queued.
  drainingQueue = true;
  for (const { callback, callSites, inExitCodeValue, swallowed, runsLater: queuedLater } of pendingMicrotasks) {
    if (ends) break;
    microtaskCallSites = callSites;
    runsLater = queuedLater;
    scheduler = undefined;
    visitedSwallowedHelpers.clear();
    visitedEscapingHelpers.clear();
    visitHelper(callback, swallowed, inExitCodeValue);
  }
  if (ends) return true;
  const orderUnknown = !exitCodeRetained && setsStatusLater && queueClearsStatus;
  return queueComplete && !orderUnknown ? exitCodeRetained : undefined;
}

// The handler's code when it is written in place or is a function, method or property of this file; undefined when it
// comes from elsewhere and cannot be read.
function handlerBody(handler: Expression, checker: CheckerAdapter): Node | undefined {
  const expression = unwrapExpression(handler);
  if (ts.isArrowFunction(expression) || ts.isFunctionExpression(expression)) return expression;
  if (!ts.isIdentifier(expression) && !ts.isPropertyAccessExpression(expression)) return;
  const declaration = checker.getSymbolAtLocation(expression)?.valueDeclaration;
  if (isMutableVariable(declaration)) return;
  return functionOf(declaration);
}

function checkUncaughtException(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  if (!sourceFile.text.includes('uncaughtException') || isIgnoredSource(sourceFile, file)) return [];
  const findings: Finding[] = [];
  walkNodes(sourceFile, (node) => {
    if (!ts.isCallExpression(node) || !isProcessListenerCall(node, checker)) return;
    const body = node.arguments[1] && handlerBody(node.arguments[1], checker);
    if (!body || endsOrRethrows(body, checker) !== false) return;
    const position = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
    findings.push({
      file,
      line: position.line + 1,
      column: position.character + 1,
      ruleId: 'uncaught-exception-continues',
      message:
        'This uncaughtException handler never exits or rethrows, so the process keeps running in an unknown state. Log the error, then shut down and exit with a non-zero code.',
    });
  });
  return findings;
}

export { checkUncaughtException };
