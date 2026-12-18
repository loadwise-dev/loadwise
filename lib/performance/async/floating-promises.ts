import { calleeName, skipParentheses } from '../analysis/call-syntax.js';
import { isDefaultLibrary, ts } from '../../shared/analysis/compiler.js';
import { primitiveValue } from '../../reliability/async-executor-values.js';
import { importedFrom, moduleName } from '../../security/bindings.js';
import { isAsyncFunction } from '../../shared/analysis/ast-helpers.js';
import { isUnshadowedGlobal, referencesOf } from '../../shared/analysis/ast-semantics.js';
import { isRequestHandler } from '../request/request-handlers.js';
import { isStandardArrayCall } from '../collections/repeated.js';
import { isTestSource } from '../analysis/review-context.js';
import { prismaModelName } from '../orm/prisma.js';
import { isResultConstructorCall } from './result-constructors.js';
import type {
  ArrowFunction,
  AwaitExpression,
  Block,
  CallExpression,
  FunctionDeclaration,
  FunctionExpression,
  MethodDeclaration,
  Node,
  Statement,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';

/** The function a call resolves to when the project declares exactly one. */
type CalleeImplementation = FunctionDeclaration | MethodDeclaration | ArrowFunction | FunctionExpression;

const rule = 'floating-promise';
const chainMethods = new Set(['then', 'catch', 'finally']);
const nullishFlags = ts.TypeFlags.Null | ts.TypeFlags.Undefined;
const fsPromiseMethods = new Set([
  'access',
  'appendFile',
  'chmod',
  'chown',
  'copyFile',
  'cp',
  'lchmod',
  'lchown',
  'link',
  'lstat',
  'lutimes',
  'mkdir',
  'mkdtemp',
  'mkdtempDisposable',
  'open',
  'opendir',
  'readdir',
  'readFile',
  'readlink',
  'realpath',
  'rename',
  'rm',
  'rmdir',
  'stat',
  'statfs',
  'symlink',
  'truncate',
  'unlink',
  'utimes',
  'writeFile',
]);
// `fs-extra/esm` is the documented ESM entry point for the fs-extra-only helpers.
const fsExtraModules = new Set(['fs-extra', 'fs-extra/esm']);
const fsExtraPromiseMethods = new Set([
  ...fsPromiseMethods,
  'copy',
  'createFile',
  'createLink',
  'createSymlink',
  'emptyDir',
  'emptydir',
  'ensureDir',
  'ensureFile',
  'ensureLink',
  'ensureSymlink',
  'mkdirp',
  'mkdirs',
  'move',
  'outputFile',
  'outputJson',
  'outputJSON',
  'pathExists',
  'readJson',
  'readJSON',
  'remove',
  'writeJson',
  'writeJSON',
]);

function hasThenMethod(type: TypeAdapter): boolean {
  const declarations = type.getProperty('then')?.declarations;
  return Boolean(
    declarations?.some(
      (declaration) =>
        declaration.kind === ts.SyntaxKind.MethodSignature || declaration.kind === ts.SyntaxKind.MethodDeclaration,
    ),
  );
}

// Promise, PromiseLike, ORM query promises and custom thenables; `any` has no `then` and stays
// quiet.
function isThenable(type: TypeAdapter): boolean {
  if (!type.isUnion()) return hasThenMethod(type);
  const members = (type.types ?? []).filter((member) => !(member.flags & (nullishFlags | ts.TypeFlags.Void)));
  return members.length > 0 && members.every(hasThenMethod);
}

function hasRejectionHandler(call: CallExpression, handlerIndex: number, checker: CheckerAdapter): boolean {
  const handler = call.arguments[handlerIndex];
  if (!handler) return false;
  if (ts.isSpreadElement(call.arguments[0]) || ts.isSpreadElement(handler)) return true;
  const value = ts.skipOuterExpressions(handler);
  if (value.kind === ts.SyntaxKind.NullKeyword || ts.isVoidExpression(value)) return false;
  const type = checker.getTypeAtLocation(value);
  return type.isUnion()
    ? (type.types ?? []).some((member) => !(member.flags & nullishFlags))
    : !(type.flags & nullishFlags);
}

// A handler on an earlier promise cannot catch a failure created by a later callback.
function canStartRejection(call: CallExpression, checker: CheckerAdapter): boolean {
  if (!hasRejectionHandler(call, 0, checker)) return false;
  const callback = ts.skipOuterExpressions(call.arguments[0]);
  if (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback)) return true;
  if (callback.parameters.some((parameter) => parameter.initializer || !ts.isIdentifier(parameter.name))) return true;
  if (ts.isBlock(callback.body)) return escapesGuard(callback.body, checker, true);
  return !primitiveValue(callback.body, checker);
}

function rejectionHandled(call: CallExpression, checker: CheckerAdapter): boolean {
  for (let current: Node = call; ts.isCallExpression(current);) {
    const callee = skipParentheses(current.expression);
    if (!ts.isPropertyAccessExpression(callee) || !chainMethods.has(callee.name.text)) return false;
    if (callee.name.text === 'catch' && hasRejectionHandler(current, 0, checker)) return true;
    if (callee.name.text === 'then' && hasRejectionHandler(current, 1, checker)) return true;
    if (callee.name.text !== 'catch' && canStartRejection(current, checker)) return false;
    current = skipParentheses(callee.expression);
  }
  return false;
}

// A builder method that returns its own receiver type (supertest `.set()`, query-builder
// `.leftJoin()`) mutates the builder in place; the promise only matters once the builder itself is
// awaited.
function returnsReceiverType(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = skipParentheses(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || chainMethods.has(callee.name.text)) return false;
  const resultSymbol = checker.getTypeAtLocation(call).getSymbol();
  return Boolean(resultSymbol) && resultSymbol === checker.getTypeAtLocation(callee.expression).getSymbol();
}

// A plain callback passed to `forEach` runs inside the function that calls `forEach`, so a promise it drops is
// judged by that function: `emails.forEach((email) => { send(email); })` in an async function floats `send()`.
// A generator callback's body never runs, since `forEach` only creates the generator. A `forEach` that project or
// package code declares may store the callback for later, so only the standard one (or an untyped call) counts.
function isForEachCallback(owner: Node, checker: CheckerAdapter): boolean {
  const call = owner.parent;
  return (
    (ts.isArrowFunction(owner) || (ts.isFunctionExpression(owner) && !owner.asteriskToken)) &&
    !isAsyncFunction(owner) &&
    ts.isCallExpression(call) &&
    call.arguments[0] === owner &&
    calleeName(call, skipParentheses) === 'forEach' &&
    !declaredOutsideDefaultLibrary(call, checker)
  );
}

function declaredOutsideDefaultLibrary(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = skipParentheses(call.expression);
  const name = ts.isPropertyAccessExpression(callee) ? callee.name : callee;
  const declarations = checker.getSymbolAtLocation(name)?.declarations ?? [];
  return declarations.some((declaration: Node) => !isDefaultLibrary(checker, declaration.getSourceFile()));
}

function runsInAsyncOrHandler(node: Node, checker: CheckerAdapter): boolean {
  let owner = ts.findAncestor(node, ts.isFunctionLike);
  while (owner && isForEachCallback(owner, checker)) owner = ts.findAncestor(owner.parent, ts.isFunctionLike);
  return owner !== undefined && (isAsyncFunction(owner) || isRequestHandler(owner));
}

function isStatement(call: CallExpression): boolean {
  let expression: Node = call;
  while (ts.isParenthesizedExpression(expression.parent)) expression = expression.parent;
  return ts.isExpressionStatement(expression.parent);
}

function awaitsInside(callback: ArrowFunction | FunctionExpression): boolean {
  let found = false;
  (function visit(node: Node): void {
    if (found || (ts.isFunctionLike(node) && node !== callback)) return;
    if (ts.isAwaitExpression(node) || (ts.isForOfStatement(node) && node.awaitModifier)) found = true;
    else ts.forEachChild(node, visit);
  })(callback);
  return found;
}

function asyncCallback(call: CallExpression): ArrowFunction | FunctionExpression | undefined {
  const callback = call.arguments[0] && skipParentheses(call.arguments[0]);
  if (callback && (ts.isArrowFunction(callback) || ts.isFunctionExpression(callback)) && isAsyncFunction(callback))
    return callback;
}

// An untyped receiver, such as a JavaScript parameter, is taken for an array: a `forEach` that waits
// for the promises its callback returns is rare.
function isUntypedForEach(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = skipParentheses(call.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    Boolean(checker.getTypeAtLocation(callee.expression).flags & ts.TypeFlags.Any)
  );
}

function isPrismaModelCall(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = skipParentheses(call.expression);
  return ts.isPropertyAccessExpression(callee) && Boolean(prismaModelName(callee.name, checker));
}

function throwsOutsideNestedFunctions(node: Node): boolean {
  let found = false;
  (function visit(child: Node): void {
    if (found || (child !== node && ts.isFunctionLike(child))) return;
    if (ts.isTryStatement(child) && child.catchClause) {
      visit(child.catchClause);
      if (child.finallyBlock) visit(child.finallyBlock);
      return;
    }
    if (ts.isThrowStatement(child)) found = true;
    else ts.forEachChild(child, visit);
  })(node);
  return found;
}

function unknownShape(type: TypeAdapter): boolean {
  return !!(
    type.flags &
    (ts.TypeFlags.Any | ts.TypeFlags.Unknown | ts.TypeFlags.TypeParameter | ts.TypeFlags.NonPrimitive)
  );
}

function possiblyCallable(type: TypeAdapter): boolean {
  if (type.isUnion()) return (type.types ?? []).some(possiblyCallable);
  return unknownShape(type) || type.getCallSignatures().length > 0 || type.getSymbol()?.name === 'Function';
}

// A signature alone cannot prove that reading then is safe. Only trust concrete data fields.
function mayAdoptThenable(type: TypeAdapter, checker: CheckerAdapter): boolean {
  if (type.isUnion()) return (type.types ?? []).some((member) => mayAdoptThenable(member, checker));
  if (unknownShape(type)) return true;
  const then = type.getProperty('then');
  if (!then)
    return (
      !!(type.flags & (ts.TypeFlags.Object | ts.TypeFlags.Intersection)) &&
      checker
        .getIndexInfosOfType(type)
        .some((index) => !!(index.keyType.flags & ts.TypeFlags.String) && possiblyCallable(index.type))
    );
  const declaration = then.valueDeclaration ?? then.declarations?.[0];
  if (
    !declaration ||
    !(
      ts.isPropertyAssignment(declaration) ||
      ts.isPropertyDeclaration(declaration) ||
      ts.isShorthandPropertyAssignment(declaration)
    )
  )
    return true;
  return possiblyCallable(checker.getTypeAtLocation(declaration.name));
}

function awaitsPlainValue(node: AwaitExpression, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(node.expression);
  if (primitiveValue(value, checker)) return true;
  if (
    !ts.isCallExpression(value) ||
    value.arguments.length > 1 ||
    !value.arguments.every((argument) => primitiveValue(argument, checker)) ||
    !resolvesWithoutRejection(value, checker)
  )
    return false;
  const declaration = checker.getResolvedSignature(value)?.declaration;
  return !!declaration && isDefaultLibrary(checker, declaration.getSourceFile());
}

// An unawaited return bypasses every enclosing catch, but a nested try can handle recovery awaits.
function escapesGuard(block: Block, checker: CheckerAdapter, recovery = false): boolean {
  let found = false;
  (function visit(child: Node): void {
    if (found || ts.isFunctionLike(child)) return;
    if (recovery && ts.isTryStatement(child) && child.catchClause) {
      found = !catchesWithoutRethrow(child, checker);
      return;
    }
    if (
      recovery &&
      (ts.isThrowStatement(child) ||
        (ts.isAwaitExpression(child) && !awaitsPlainValue(child, checker)) ||
        (ts.isCallExpression(child) && throwsSynchronously(child, checker)) ||
        ((ts.isPropertyAccessExpression(child) || ts.isNewExpression(child)) && throwsOnAccess(child, checker)) ||
        (ts.isForOfStatement(child) && child.awaitModifier))
    )
      found = true;
    else if (
      ts.isReturnStatement(child) &&
      child.expression &&
      !ts.isAwaitExpression(skipParentheses(child.expression))
    ) {
      found =
        !isResultConstructorCall(child.expression, checker) &&
        mayAdoptThenable(checker.getTypeAtLocation(child.expression), checker);
      if (!found) visit(child.expression);
    } else ts.forEachChild(child, visit);
  })(block);
  return found;
}

function catchesWithoutRethrow(statement: Statement, checker: CheckerAdapter): boolean {
  return (
    ts.isTryStatement(statement) &&
    statement.catchClause !== undefined &&
    (!statement.catchClause.variableDeclaration || ts.isIdentifier(statement.catchClause.variableDeclaration.name)) &&
    !escapesGuard(statement.tryBlock, checker) &&
    !escapesGuard(statement.catchClause.block, checker, true) &&
    !(statement.finallyBlock && escapesGuard(statement.finallyBlock, checker, true))
  );
}

function containedByTryCatch(callee: CalleeImplementation, checker: CheckerAdapter): boolean {
  const { body } = callee;
  if (!isAsyncFunction(callee) || !body || !ts.isBlock(body) || body.statements.length !== 1) return false;
  return catchesWithoutRethrow(body.statements[0], checker);
}

function throwsOnAccess(node: Node, checker: CheckerAdapter): boolean {
  if (ts.isNewExpression(node)) {
    const declaration = checker.getResolvedSignature(node)?.declaration;
    return !!declaration && ts.isConstructorDeclaration(declaration) && throwsOutsideNestedFunctions(declaration);
  }
  return !!checker
    .getSymbolAtLocation(node)
    ?.declarations?.some(
      (declaration) => ts.isGetAccessorDeclaration(declaration) && throwsOutsideNestedFunctions(declaration),
    );
}

function throwsSynchronously(call: CallExpression, checker: CheckerAdapter): boolean {
  if (checker.getTypeAtLocation(call).flags & ts.TypeFlags.Never) return true;
  const target = ts.skipOuterExpressions(call.expression);
  const implementation =
    ts.isArrowFunction(target) || ts.isFunctionExpression(target)
      ? target
      : (calleeImplementation(call, checker) ??
        checker
          .getSymbolAtLocation(target)
          ?.declarations?.find(
            (declaration): declaration is FunctionDeclaration | MethodDeclaration =>
              (ts.isFunctionDeclaration(declaration) || ts.isMethodDeclaration(declaration)) && !!declaration.body,
          ));
  return (
    !!implementation &&
    !implementation.asteriskToken &&
    !isAsyncFunction(implementation) &&
    throwsOutsideNestedFunctions(implementation)
  );
}

// A logger acquired before the guard may still throw synchronously. Only credit a
// zero-argument factory whose result is used exclusively for catch diagnostics.
function diagnosticSetup(statement: Statement, body: Block, recovery: Block, checker: CheckerAdapter): boolean {
  if (!ts.isVariableStatement(statement)) return false;
  const { declarations, flags } = statement.declarationList;
  if (!(flags & ts.NodeFlags.Const) || declarations.length !== 1) return false;
  const { name, initializer } = declarations[0];
  if (
    !ts.isIdentifier(name) ||
    !initializer ||
    !ts.isCallExpression(initializer) ||
    !ts.isIdentifier(initializer.expression) ||
    initializer.arguments.length
  )
    return false;
  if (mayAdoptThenable(checker.getTypeAtLocation(initializer), checker) || throwsSynchronously(initializer, checker))
    return false;
  const uses = referencesOf(name, body, checker);
  return (
    uses.length > 0 &&
    uses.every((use) => {
      const access = use.parent;
      return (
        use.pos >= recovery.pos &&
        use.end <= recovery.end &&
        ts.isPropertyAccessExpression(access) &&
        access.expression === use &&
        ['warn', 'error', 'log'].includes(access.name.text) &&
        ts.isCallExpression(access.parent) &&
        access.parent.expression === access
      );
    })
  );
}

function disabledOption(call: CallExpression): string | undefined {
  if (call.arguments.length !== 1 || !ts.isIdentifier(call.expression)) return;
  const argument = ts.skipOuterExpressions(call.arguments[0]);
  if (!ts.isObjectLiteralExpression(argument) || argument.properties.length !== 1) return;
  const property = argument.properties[0];
  if (
    !ts.isPropertyAssignment(property) ||
    !(ts.isIdentifier(property.name) || ts.isStringLiteral(property.name)) ||
    property.name.text === '__proto__' ||
    property.initializer.kind !== ts.SyntaxKind.FalseKeyword
  )
    return;
  return property.name.text;
}

// Follow a literal option through a constant binding to an async helper.
// Only a disabled branch and a final try/catch are allowed after setup.
function skipsUnguardedBranch(call: CallExpression, callee: CalleeImplementation, checker: CheckerAdapter): boolean {
  const option = disabledOption(call);
  const { body, parameters, parent } = callee;
  if (
    !option ||
    !ts.isVariableDeclaration(parent) ||
    !(parent.parent.flags & ts.NodeFlags.Const) ||
    !body ||
    !ts.isBlock(body) ||
    !isAsyncFunction(callee) ||
    parameters.length !== 1 ||
    parameters[0].dotDotDotToken ||
    !ts.isIdentifier(parameters[0].name)
  )
    return false;
  const statements = body.statements;
  if (statements.length < 2 || statements.length > 3) return false;
  const guard = statements[statements.length - 2];
  const last = statements[statements.length - 1];
  if (!ts.isIfStatement(guard) || guard.elseStatement || !ts.isTryStatement(last) || !last.catchClause) return false;
  const test = ts.skipOuterExpressions(guard.expression);
  if (
    !ts.isPropertyAccessExpression(test) ||
    test.name.text !== option ||
    !ts.isIdentifier(test.expression) ||
    checker.getSymbolAtLocation(test.expression)?.valueDeclaration !== parameters[0]
  )
    return false;
  return (
    (statements.length === 2 || diagnosticSetup(statements[0], body, last.catchClause.block, checker)) &&
    catchesWithoutRethrow(last, checker)
  );
}

function containedByCatchHandler(callee: CalleeImplementation, checker: CheckerAdapter): boolean {
  let result: Node | undefined = callee.body;
  if (!result) return false;
  if (ts.isBlock(result)) {
    const [statement] = result.statements;
    if (result.statements.length !== 1 || !ts.isReturnStatement(statement) || !statement.expression) return false;
    result = statement.expression;
  }
  result = skipParentheses(result);
  if (!ts.isCallExpression(result) || result.arguments.length !== 1) return false;
  const method = skipParentheses(result.expression);
  if (!ts.isPropertyAccessExpression(method) || method.name.text !== 'catch') return false;
  const handler = skipParentheses(result.arguments[0]);
  if (ts.isArrowFunction(handler) || ts.isFunctionExpression(handler)) {
    if (throwsOutsideNestedFunctions(handler)) return false;
  } else if (!ts.isIdentifier(handler)) return false;
  // A handler whose result is itself a promise can reject the chain again.
  const signatures = checker.getTypeAtLocation(handler).getCallSignatures();
  return (
    signatures.length > 0 && signatures.every((signature) => !isThenable(checker.getReturnTypeOfSignature(signature)))
  );
}

function calleeImplementation(call: CallExpression, checker: CheckerAdapter): CalleeImplementation | undefined {
  let symbol = checker.getSymbolAtLocation(skipParentheses(call.expression));
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  const declarations = symbol?.declarations;
  if (declarations?.length !== 1) return;
  const [declaration] = declarations;
  const implementation =
    ts.isVariableDeclaration(declaration) && declaration.initializer
      ? skipParentheses(declaration.initializer)
      : ts.isPropertyAssignment(declaration) && declaration.initializer
        ? skipParentheses(declaration.initializer)
        : declaration;
  if (
    (ts.isFunctionDeclaration(implementation) ||
      ts.isMethodDeclaration(implementation) ||
      ts.isArrowFunction(implementation) ||
      ts.isFunctionExpression(implementation)) &&
    implementation.body
  )
    return implementation;
}

// `pubsub.publish(...)` / `eventBus.emit(...)` fan an event out to subscribers; callers
// deliberately do not wait on it.
const eventPublishMethods = new Set(['publish', 'emit', 'dispatch']);
const eventBusReceiverName = /pub-?sub|event-?bus|event-?emitter|message-?bus/i;

function isEventPublish(call: CallExpression): boolean {
  const callee = skipParentheses(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !eventPublishMethods.has(callee.name.text)) return false;
  const receiver = skipParentheses(callee.expression);
  const receiverName = ts.isPropertyAccessExpression(receiver)
    ? receiver.name.text
    : ts.isIdentifier(receiver) || ts.isLiteralExpression(receiver)
      ? receiver.text
      : undefined;
  return receiverName !== undefined && eventBusReceiverName.test(receiverName);
}

function contextualReason(call: CallExpression, checker: CheckerAdapter): string | undefined {
  if (isEventPublish(call))
    return 'Publishing to a pub/sub or event bus is usually deliberate fire-and-forget fan-out. Confirm a failed publish may go unnoticed.';
  const callee = calleeImplementation(call, checker);
  if (!callee) return;
  if (skipsUnguardedBranch(call, callee, checker))
    return 'This literal option skips the branch before the helper catches its awaited failures. Check whether setup or logging can throw and whether the caller must wait for completion.';
  return containedByTryCatch(callee, checker) || containedByCatchHandler(callee, checker)
    ? 'The called helper catches its own failures without rethrowing, so this is likely deliberate background work. Confirm the caller does not need it to finish first.'
    : undefined;
}

function hasCallbackArgument(call: CallExpression, checker: CheckerAdapter): boolean {
  const last = call.arguments.at(-1);
  if (!last) return false;
  const value = skipParentheses(last);
  if (ts.isSpreadElement(value) || ts.isArrowFunction(value) || ts.isFunctionExpression(value)) return true;
  const type = checker.getTypeAtLocation(value);
  // An untyped argument after the path may be the callback, so it cannot prove promise mode.
  if (call.arguments.length > 1 && type.flags & ts.TypeFlags.Any) return true;
  return checker.getNonNullableType(type).getCallSignatures().length > 0;
}

// The module a call receiver stands for: an imported or required binding, an inline
// `require('fs-extra')`, or `fs.promises` and the `promises` export of `fs` as `fs/promises`.
function receiverModule(receiver: Node, checker: CheckerAdapter): string | undefined {
  if (
    ts.isCallExpression(receiver) &&
    ts.isIdentifier(receiver.expression) &&
    receiver.expression.text === 'require' &&
    // A `require` declared in project source is a local function, not Node's module loader.
    (checker.getSymbolAtLocation(receiver.expression)?.declarations ?? []).every(
      (declaration) => declaration.getSourceFile().isDeclarationFile,
    ) &&
    receiver.arguments.length === 1 &&
    ts.isStringLiteralLike(receiver.arguments[0])
  )
    return moduleName(receiver.arguments[0].text);
  if (ts.isPropertyAccessExpression(receiver) && receiver.name.text === 'promises')
    return receiverModule(skipParentheses(receiver.expression), checker) === 'fs' ? 'fs/promises' : undefined;
  const binding = importedFrom(receiver, checker);
  return binding?.module === 'fs' && binding.exported === 'promises' ? 'fs/promises' : binding?.module;
}

// When `@types/fs-extra` or `@types/node` is absent, calls to `fs-extra` and `fs/promises` degrade
// to `any` even though they return promises (for `fs-extra`, when no callback is passed).
function isUntypedPromiseModuleCall(call: CallExpression, checker: CheckerAdapter): boolean {
  if (!(checker.getTypeAtLocation(call).flags & ts.TypeFlags.Any)) return false;
  const callee = skipParentheses(call.expression);
  if (ts.isPropertyAccessExpression(callee)) {
    const receiver = skipParentheses(callee.expression);
    // `.then()` / `.finally()` on an untyped module call is still that promise; handled chains return earlier.
    if (chainMethods.has(callee.name.text))
      return ts.isCallExpression(receiver) && isUntypedPromiseModuleCall(receiver, checker);
    const source = receiverModule(receiver, checker);
    const method = callee.name.text;
    if (source === 'fs/promises') return fsPromiseMethods.has(method);
    if (source !== undefined && fsExtraModules.has(source))
      return fsExtraPromiseMethods.has(method) && !hasCallbackArgument(call, checker);
    return false;
  }
  if (!ts.isIdentifier(callee)) return false;
  const binding = importedFrom(callee, checker);
  if (!binding?.exported) return false;
  if (binding.module === 'fs/promises') return fsPromiseMethods.has(binding.exported);
  if (fsExtraModules.has(binding.module)) {
    return fsExtraPromiseMethods.has(binding.exported) && !hasCallbackArgument(call, checker);
  }
  return false;
}

const javaScriptFile = /\.[cm]?jsx?$/i;

// Plain JavaScript has no types to prove a promise, but `.then(() => ...)` or `.finally(() => ...)` with
// inline callbacks on an untyped receiver is promise chaining; TypeScript keeps relying on the type.
function isUntypedJavaScriptChain(call: CallExpression, checker: CheckerAdapter): boolean {
  if (!javaScriptFile.test(call.getSourceFile().fileName)) return false;
  const callee = skipParentheses(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !chainMethods.has(callee.name.text)) return false;
  const callbacks = call.arguments.map((argument) => skipParentheses(argument));
  return (
    callbacks.length > 0 &&
    callbacks.every((callback) => ts.isArrowFunction(callback) || ts.isFunctionExpression(callback)) &&
    Boolean(checker.getTypeAtLocation(callee.expression).flags & ts.TypeFlags.Any)
  );
}

// `Promise.resolve()` or `Promise.resolve(value)` with a value that is not thenable cannot reject.
function resolvesWithoutRejection(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = skipParentheses(call.expression);
  if (
    !ts.isPropertyAccessExpression(callee) ||
    !isUnshadowedGlobal(callee.expression, 'Promise', checker) ||
    callee.name.text !== 'resolve'
  )
    return false;
  const [value] = call.arguments;
  return !value || !isThenable(checker.getTypeAtLocation(value));
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  if (isTestSource(call.getSourceFile().fileName)) return;
  const name = calleeName(call, skipParentheses);
  const standardArrayForEach = name === 'forEach' && isStandardArrayCall(call, context.checker);
  if (name === 'forEach' && (standardArrayForEach || isUntypedForEach(call, context.checker))) {
    const callback = asyncCallback(call);
    if (!callback || !awaitsInside(callback) || !isStatement(call)) return;
    if (!standardArrayForEach) {
      // The fixer anchors to the method name only when the checker can establish array semantics.
      context.report(
        callback,
        rule,
        'An async callback passed to `forEach` on an untyped receiver may return a promise the method ignores. Check whether the method waits for callbacks and handles rejections.',
      );
      return;
    }
    context.report(
      ts.isPropertyAccessExpression(call.expression) ? call.expression.name : call,
      rule,
      '`forEach` ignores the promises its async callback returns, so the loop does not wait for the awaits inside and a rejection can go unhandled. ' +
        'Use `await Promise.all(items.map(async (item) => ...))` to run them together, or a `for...of` loop with `await` to keep them in order.',
    );
    return;
  }
  if (!runsInAsyncOrHandler(call, context.checker)) return;
  if (!isStatement(call) || (name !== undefined && context.fireAndForgetNames.has(name))) return;
  if (
    resolvesWithoutRejection(call, context.checker) ||
    rejectionHandled(call, context.checker) ||
    returnsReceiverType(call, context.checker) ||
    (!isThenable(context.checker.getTypeAtLocation(call)) &&
      !isUntypedPromiseModuleCall(call, context.checker) &&
      !isUntypedJavaScriptChain(call, context.checker))
  )
    return;
  if (isPrismaModelCall(call, context.checker)) {
    context.report(
      call,
      rule,
      `\`${name}()\` returns a lazy PrismaPromise, so this query never runs: Prisma sends it only when it is awaited or \`.then()\` is called, and \`void\` does not start it either. ` +
        'Await it, or return it to a caller that awaits it.',
    );
    return;
  }
  context.report(
    call,
    rule,
    `\`${name ?? 'This call'}()\` returns a promise that is neither awaited nor given a rejection handler. The caller carries on before the work is done, and a rejection can go unhandled. ` +
      'Await it, return it, or add `.catch(handler)`. For deliberate background work, mark it with `void` and handle failures with `.catch`, or list the helper under `fireAndForget` in the query policy.',
    contextualReason(call, context.checker),
  );
}

export { check };
