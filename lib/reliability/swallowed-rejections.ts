import { ts } from '../shared/analysis/compiler.js';
import { isUnshadowedGlobal, outermostExpression, referencesOf } from '../shared/analysis/ast-semantics.js';
import type {
  ArrowFunction,
  Block,
  CallExpression,
  Expression,
  FunctionExpression,
  Node,
  SourceFile,
  TypeNode,
} from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';
import { enclosingFunction } from '../shared/analysis/ast-helpers.js';
import {
  cleanupMethods,
  withoutWrappers,
  calleeNames,
  isLoggingCall,
  hasComment,
  insideCleanupPath,
  nextStatement,
  fallbackWording,
  messageText,
  logExplainsFallback,
  hasExplanatoryLeadingComment,
  advice,
  reportsFailure,
} from './swallowed-error-helpers.js';

function isPromiseTypeNode(type: TypeNode | undefined): boolean {
  return (
    type !== undefined &&
    ts.isTypeReferenceNode(type) &&
    ts.isIdentifier(type.typeName) &&
    (type.typeName.text === 'Promise' || type.typeName.text === 'PromiseLike')
  );
}

function declaresPromiseParameter(node: Node, name: string): boolean {
  if (!ts.isFunctionLike(node)) return false;
  return node.parameters.some(
    (param) => ts.isIdentifier(param.name) && param.name.text === name && isPromiseTypeNode(param.type),
  );
}

function isPromiseTypedName(name: string, scopeNode: Node): boolean {
  for (let current: Node | undefined = scopeNode; current; current = current.parent) {
    if (ts.isFunctionLike(current)) {
      const param = current.parameters.find((entry) => ts.isIdentifier(entry.name) && entry.name.text === name);
      if (param) return isPromiseTypeNode(param.type);
    }
    if (!ts.isBlock(current) && !ts.isSourceFile(current)) continue;
    for (const statement of current.statements) {
      if (!ts.isVariableStatement(statement)) continue;
      const declaration = statement.declarationList.declarations.find(
        (entry) => ts.isIdentifier(entry.name) && entry.name.text === name,
      );
      if (declaration)
        return (
          isPromiseTypeNode(declaration.type) ||
          !!(declaration.initializer && isPromiseReceiver(declaration.initializer, false))
        );
    }
  }
  return false;
}

function isRejectionHandler(receiver: Expression, checker?: CheckerAdapter): boolean {
  if (isPromiseReceiver(receiver)) return true;
  if (!checker) return false;
  const type = checker.getTypeAtLocation(receiver);
  if (!type.getProperty('then')) return false;
  const awaited = checker.getAwaitedType(type);
  return !!awaited && awaited !== type;
}

function isPromiseReceiver(expression: Expression, allowLookup = true): boolean {
  const receiver = withoutWrappers(expression);
  if (ts.isNewExpression(receiver) && ts.isIdentifier(receiver.expression) && receiver.expression.text === 'Promise') {
    return true;
  }
  if (ts.isCallExpression(receiver)) {
    const callee = withoutWrappers(receiver.expression);
    if (ts.isPropertyAccessExpression(callee)) {
      const target = withoutWrappers(callee.expression);
      if (ts.isIdentifier(target) && target.text === 'Promise') return true;
      if (['then', 'catch', 'finally'].includes(callee.name.text)) return true;
    }
    if (ts.isIdentifier(callee) && callee.text === 'fetch') return true;
  }
  if (allowLookup && ts.isIdentifier(receiver)) {
    return isPromiseTypedName(receiver.text, receiver);
  }
  return false;
}

function promiseSwallowKind(sourceFile: SourceFile, body: Block | Expression): 'empty' | 'logs' | undefined {
  if (!ts.isBlock(body)) {
    if (
      ts.getLeadingCommentRanges(sourceFile.text, body.pos)?.length ||
      ts.getTrailingCommentRanges(sourceFile.text, body.pos)?.length ||
      ts.getTrailingCommentRanges(sourceFile.text, body.end)?.length
    )
      return;
    const expression = withoutWrappers(body);
    const call = ts.isAwaitExpression(expression) ? withoutWrappers(expression.expression) : expression;
    if (ts.isCallExpression(call) && isLoggingCall(call) && !fallbackWording.test(messageText(call))) return 'logs';
    return;
  }
  if (hasComment(sourceFile, body)) return;
  if (!body.statements.length) return 'empty';
  if (body.statements.every(isLoggingCall) && !logExplainsFallback(body.statements)) return 'logs';
}

function returnsCatchResult(call: CallExpression): boolean {
  const parent = outermostExpression(call).parent;
  const owner = ts.isAwaitExpression(parent) ? outermostExpression(parent).parent : parent;
  return ts.isReturnStatement(owner) || ts.isArrowFunction(owner);
}

// An empty or log-only block resolves to undefined. The next guard handles precisely that result.
function guardsMissingResult(call: CallExpression): boolean {
  const awaited = outermostExpression(call).parent;
  if (!ts.isAwaitExpression(awaited)) return false;
  const declaration = outermostExpression(awaited).parent;
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  const list = declaration.parent;
  if (!ts.isVariableDeclarationList(list) || list.declarations.length !== 1 || !ts.isVariableStatement(list.parent))
    return false;
  const guard = nextStatement(list.parent);
  if (!guard || !ts.isIfStatement(guard)) return false;
  const condition = withoutWrappers(guard.expression);
  if (!ts.isPrefixUnaryExpression(condition) || condition.operator !== ts.SyntaxKind.ExclamationToken) return false;
  const target = withoutWrappers(condition.operand);
  return ts.isIdentifier(target) && target.text === declaration.name.text && reportsFailure(guard.thenStatement);
}

// Attaching a no-op rejection observer does not change the original promise.
// Require that the next statement still hands that very promise to the caller.
function forwardsOriginalPromise(call: CallExpression, receiver: Expression, checker?: CheckerAdapter): boolean {
  if (!checker || !ts.isIdentifier(receiver)) return false;
  const statement = outermostExpression(call).parent;
  if (!ts.isExpressionStatement(statement)) return false;
  const next = nextStatement(statement);
  if (!next) return false;
  const returned = ts.isTryStatement(next) && !next.catchClause ? next.tryBlock.statements[0] : next;
  if (!returned || !ts.isReturnStatement(returned) || !returned.expression) return false;
  const binding = checker.getSymbolAtLocation(receiver);
  if (!binding) return false;
  const samePromise = (node: Node) => ts.isIdentifier(node) && checker.getSymbolAtLocation(node) === binding;
  const value = ts.isAwaitExpression(returned.expression) ? returned.expression.expression : returned.expression;
  if (samePromise(value)) return true;
  if (
    !ts.isCallExpression(value) ||
    !ts.isPropertyAccessExpression(value.expression) ||
    value.expression.name.text !== 'race' ||
    !isUnshadowedGlobal(value.expression.expression, 'Promise', checker)
  )
    return false;
  const candidates = value.arguments[0];
  return !!candidates && ts.isArrayLiteralExpression(candidates) && candidates.elements.some(samePromise);
}

function rejectedAnimation(receiver: Expression, checker: CheckerAdapter): boolean {
  if (
    !ts.isCallExpression(receiver) ||
    !ts.isPropertyAccessExpression(receiver.expression) ||
    receiver.expression.name.text !== 'then'
  )
    return false;
  const completed = receiver.expression.expression;
  if (!ts.isPropertyAccessExpression(completed) || completed.name.text !== 'finished') return false;
  const animation = completed.expression;
  if (checker.getTypeAtLocation(animation).getSymbol()?.name === 'Animation') return true;
  const binding = checker.getSymbolAtLocation(animation)?.valueDeclaration;
  const initial = binding && ts.isVariableDeclaration(binding) && binding.initializer;
  return (
    !!initial &&
    ts.isCallExpression(initial) &&
    ts.isPropertyAccessExpression(initial.expression) &&
    initial.expression.name.text === 'animate'
  );
}

function checksSettlement(call: CallExpression, receiver: Expression): boolean {
  if (!ts.isIdentifier(receiver)) return false;
  const limit = call.parent;
  if (
    !ts.isCallExpression(limit) ||
    limit.arguments[0] !== call ||
    !ts.isAwaitExpression(limit.parent) ||
    !/timeout/i.test(calleeNames(limit).at(-1) ?? '')
  )
    return false;
  const statement = limit.parent.parent;
  const block = statement.parent;
  if (
    !ts.isExpressionStatement(statement) ||
    !ts.isBlock(block) ||
    !ts.isTryStatement(block.parent) ||
    block.parent.tryBlock !== block ||
    block.statements.length !== 2 ||
    block.statements[0] !== statement
  )
    return false;
  const [, success] = block.statements;
  const failure = block.parent.catchClause?.block.statements;
  const owner = enclosingFunction(call);
  return (
    !!owner &&
    declaresPromiseParameter(owner, receiver.text) &&
    !!owner.name &&
    /settl/i.test(owner.name.getText()) &&
    ts.isReturnStatement(success) &&
    success.expression?.kind === ts.SyntaxKind.TrueKeyword &&
    failure?.length === 1 &&
    ts.isReturnStatement(failure[0]) &&
    failure[0].expression?.kind === ts.SyntaxKind.FalseKeyword
  );
}

function rejectionContext(call: CallExpression, receiver: Expression, checker?: CheckerAdapter): string | undefined {
  if (!checker) return;
  if (checksSettlement(call, receiver))
    return 'The caller checks whether its promise settled before a timeout. Verify that rejection should count as settlement.';
  const discard = outermostExpression(call).parent;
  if (ts.isVoidExpression(discard)) {
    const block = discard.parent.parent;
    if (
      ts.isBlock(block) &&
      ts.isTryStatement(block.parent) &&
      block.parent.tryBlock === block &&
      block.parent.catchClause &&
      !block.parent.catchClause.block.statements.length &&
      hasComment(call.getSourceFile(), block.parent.catchClause.block)
    )
      return 'The enclosing catch documents a fallback. Verify that it also applies to this explicitly discarded task.';
    if (rejectedAnimation(receiver, checker))
      return 'A cancelled animation can reject its completion promise. Check whether the completion handler can also fail.';
  }
  if (
    !ts.isExpressionStatement(discard) ||
    !ts.isCallExpression(receiver) ||
    !ts.isPropertyAccessExpression(receiver.expression) ||
    receiver.expression.name.text !== 'resolve' ||
    !isUnshadowedGlobal(receiver.expression.expression, 'Promise', checker)
  )
    return;
  const cleanup = receiver.arguments[0];
  if (
    cleanup &&
    ts.isCallExpression(cleanup) &&
    !cleanup.arguments.length &&
    cleanupMethods.has(calleeNames(cleanup).at(-1) ?? '')
  )
    return 'This observes a cleanup promise. Verify whether a failure should be logged or propagated.';
}

function observesPendingField(call: CallExpression, receiver: Expression, checker?: CheckerAdapter): boolean {
  if (!checker || !ts.isExpressionStatement(outermostExpression(call).parent)) return false;
  if (
    !ts.isPropertyAccessExpression(receiver) ||
    receiver.expression.kind !== ts.SyntaxKind.ThisKeyword ||
    !ts.isIdentifier(receiver.name)
  )
    return false;
  const owner = ts.findAncestor(call, ts.isClassLike);
  if (!owner || !/\bsuppress unhandled rejection\b/i.test(call.getFullText().slice(0, call.getLeadingTriviaWidth())))
    return false;
  return referencesOf(receiver.name, owner, checker).some(
    ({ parent }) =>
      ts.isPropertyAccessExpression(parent) &&
      parent.expression.kind === ts.SyntaxKind.ThisKeyword &&
      ts.isAwaitExpression(outermostExpression(parent).parent),
  );
}

function finalizerCleanup(call: CallExpression, receiver: Expression): boolean {
  if (
    !ts.isCallExpression(receiver) ||
    !/^(?:cleanup|dispose|unlink|rm|close)$/.test(calleeNames(receiver).at(-1) ?? '')
  )
    return false;
  const callback = outermostExpression(call).parent;
  if (!ts.isArrowFunction(callback)) return false;
  const finalizer = callback.parent;
  return (
    ts.isCallExpression(finalizer) &&
    finalizer.arguments[0] === callback &&
    ts.isPropertyAccessExpression(finalizer.expression) &&
    finalizer.expression.name.text === 'finally'
  );
}

// A terminal background task has no success continuation. Require an explicit discard or a
// timer callback and a logger that actually receives the rejection.
function observesRejection(
  call: CallExpression,
  receiver: Expression,
  callback: ArrowFunction | FunctionExpression,
  checker?: CheckerAdapter,
): boolean {
  if (!logsRejection(callback)) return false;
  const parent = outermostExpression(call).parent;
  const statement = ts.isVoidExpression(parent) ? outermostExpression(parent).parent : parent;
  if (!ts.isExpressionStatement(statement)) return false;
  const body = statement.parent;
  if (!ts.isBlock(body) || body.statements.at(-1) !== statement) return false;
  const owner = body.parent;
  if (!ts.isFunctionLike(owner)) return false;
  if (ts.isVoidExpression(parent)) return true;
  // Observing a caller-supplied promise leaves the original rejection visible to the caller.
  if (body.statements.length === 1 && ts.isIdentifier(receiver) && owner.type?.kind === ts.SyntaxKind.VoidKeyword)
    return declaresPromiseParameter(owner, receiver.text);
  const timer = owner.parent;
  return (
    !!checker &&
    ts.isCallExpression(timer) &&
    timer.arguments[0] === owner &&
    isUnshadowedGlobal(timer.expression, 'setTimeout', checker)
  );
}

function logsRejection(callback: ArrowFunction | FunctionExpression): boolean {
  const error = callback.parameters[0]?.name;
  if (!error || !ts.isIdentifier(error) || ts.isBlock(callback.body)) return false;
  const logger = withoutWrappers(callback.body);
  if (!ts.isCallExpression(logger)) return false;
  return logger.arguments.some((argument) => {
    const value =
      ts.isPropertyAccessExpression(argument) && argument.name.text === 'stack' ? argument.expression : argument;
    return ts.isIdentifier(value) && value.text === error.text;
  });
}

// `logger.error('failed', { err })` hands the rejection to the logger inside a context object.
function logsRejectionInContext(callback: ArrowFunction | FunctionExpression): boolean {
  const error = callback.parameters[0]?.name;
  if (!error || !ts.isIdentifier(error) || ts.isBlock(callback.body)) return false;
  const logger = withoutWrappers(callback.body);
  if (!ts.isCallExpression(logger)) return false;
  return logger.arguments.some(
    (argument) =>
      ts.isObjectLiteralExpression(argument) &&
      argument.properties.some(
        (property) =>
          (ts.isShorthandPropertyAssignment(property) && property.name.text === error.text) ||
          (ts.isPropertyAssignment(property) &&
            ts.isIdentifier(property.initializer) &&
            property.initializer.text === error.text),
      ),
  );
}

// A detached task (not awaited, not returned) that logs its own rejection is the usual shape of
// secondary bookkeeping, but only the author knows whether the caller needs its result.
function detachedTaskLogsFailure(call: CallExpression, callback: ArrowFunction | FunctionExpression): boolean {
  if (!logsRejection(callback) && !logsRejectionInContext(callback)) return false;
  const statement = outermostExpression(call).parent;
  return ts.isExpressionStatement(statement) && enclosingFunction(statement) !== undefined;
}

const resourceReleaseMethods = new Set(['cancel', 'close', 'destroy', 'release', 'disconnect']);
// Streams, sockets and handles whose release only frees the resource. `subscription.cancel()` or
// `order.close()` can be a business operation whose failure matters, so other receivers stay reported.
const resourceTypes = new Set([
  'ReadableStream',
  'ReadableStreamDefaultReader',
  'ReadableStreamBYOBReader',
  'WritableStream',
  'WritableStreamDefaultWriter',
  'Readable',
  'Writable',
  'Duplex',
  'Transform',
  'Socket',
  'WebSocket',
  'FileHandle',
  'PoolClient',
]);
const resourceReceiverName = /(?:reader|writer|stream|socket|filehandle)$/i;

function isResourceReceiver(receiver: Expression, checker?: CheckerAdapter): boolean {
  const target = withoutWrappers(receiver);
  if (ts.isIdentifier(target) && resourceReceiverName.test(target.text)) return true;
  try {
    return resourceTypes.has(checker?.getTypeAtLocation(target).getSymbol()?.name ?? '');
  } catch {
    return false;
  }
}

// `await reader.cancel().catch(() => {})` releases a stream or socket whose result was already obtained.
function releasesResource(receiver: Expression, checker?: CheckerAdapter): boolean {
  const call = withoutWrappers(receiver);
  if (!ts.isCallExpression(call) || call.arguments.length) return false;
  const callee = withoutWrappers(call.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    resourceReleaseMethods.has(callee.name.text) &&
    isResourceReceiver(callee.expression, checker)
  );
}

function rejectionCallback(call: CallExpression, method: string): ArrowFunction | FunctionExpression | undefined {
  if (method !== 'catch' && method !== 'then') return;
  const callback = call.arguments[method === 'catch' ? 0 : 1];
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return;
  if (insideCleanupPath(call)) return;
  // A terminal concise callback hands the logger's return value to the caller as a fallback.
  if (!ts.isBlock(callback.body) && returnsCatchResult(call)) return;
  return callback;
}

function handlesRejection(node: CallExpression, receiver: Expression, checker?: CheckerAdapter): boolean {
  return (
    guardsMissingResult(node) ||
    forwardsOriginalPromise(node, receiver, checker) ||
    observesPendingField(node, receiver, checker) ||
    finalizerCleanup(node, receiver)
  );
}

export function swallowedRejection(
  node: CallExpression,
  sourceFile: SourceFile,
  file: string,
  checker?: CheckerAdapter,
): Finding | undefined {
  if (!ts.isPropertyAccessExpression(node.expression)) return;
  const callback = rejectionCallback(node, node.expression.name.text);
  if (!callback) return;
  const statement = ts.findAncestor(node.parent, (parent) =>
    ts.isFunctionLike(parent) ? 'quit' : ts.isStatement(parent),
  );
  if (hasExplanatoryLeadingComment(sourceFile, statement?.pos ?? node.pos)) return;
  const kind = promiseSwallowKind(sourceFile, callback.body);
  if (!kind || (kind === 'logs' && observesRejection(node, node.expression.expression, callback, checker))) return;
  const receiver = node.expression.expression;
  if (hasExplanatoryLeadingComment(sourceFile, callback.pos) || hasExplanatoryLeadingComment(sourceFile, receiver.end))
    return;
  if (!isRejectionHandler(receiver, checker)) return;
  if (kind === 'empty' && node.expression.name.text === 'catch' && releasesResource(receiver, checker)) return;
  if (node.expression.name.text === 'catch' && ts.isBlock(callback.body) && handlesRejection(node, receiver, checker))
    return;
  const position = sourceFile.getLineAndCharacterOfPosition(callback.getStart(sourceFile));
  return {
    file,
    line: position.line + 1,
    column: position.character + 1,
    ruleId: 'swallowed-error',
    message: (kind === 'empty' ? 'This catch callback is empty.' : 'This catch callback only logs the error.') + advice,
    contextualReason:
      rejectionContext(node, receiver, checker) ??
      (kind === 'logs' && detachedTaskLogsFailure(node, callback)
        ? 'This detached task logs its own failure. Verify that the caller does not depend on its result.'
        : undefined),
  };
}
