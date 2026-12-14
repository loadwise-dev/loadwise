// When a callback passed to a call, or an awaited async function, has finished running, and which members are built in.
import { isDefaultLibrary, ts } from '../shared/analysis/compiler.js';
import { REACT_MODULES, importedName } from '../performance/frontend/frontend-helpers.js';
import {
  constInitializer,
  effectiveProperty,
  immediateInvocation,
  staticMemberName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { argumentOverridePersists } from './callback-loop-overrides.js';
import { walkNodes } from './walk.js';
import { isAccess } from './source-helpers.js';
import type { AccessExpression } from './source-helpers.js';
import type {
  BinaryExpression,
  Block,
  CallExpression,
  Expression,
  ExpressionStatement,
  Identifier,
  Node,
  SourceFile,
  Statement,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../shared/types.js';

// Built-in methods that run a callback before they return, and the default library interfaces that declare them that
// way. Lazy iterator helpers and look-alike methods declared on other types are not among them.
const synchronousCallbackMethods = new Set([
  'every',
  'filter',
  'find',
  'findIndex',
  'findLast',
  'findLastIndex',
  'flatMap',
  'forEach',
  'from',
  'map',
  'reduce',
  'reduceRight',
  'replace',
  'replaceAll',
  'some',
  'sort',
  'toSorted',
]);
const synchronousCallbackOwner =
  /^(?:(?:Readonly)?(?:Array|Map|Set)|ArrayConstructor|String|(?:Big)?(?:Int|Uint|Float)\d+(?:Clamped)?Array)$/;
const groupingOwner = /^(?:Map|Object)Constructor$/;
// Methods whose callback results form the list they return.
const listMappingMethods = new Set(['flatMap', 'from', 'map']);
// Promise methods that run a callback before the promise they return settles.
const promiseStepMethods = new Set(['catch', 'finally', 'then']);
const promiseOwner = /^Promise(?:Like)?$/;
const promiseRejectMethods = new Set(['reject']);
const arrayForEachMethods = new Set(['forEach']);
// Which arguments a method calls, when it is not just the first. A function anywhere else, such as a `thisArg`, is
// only passed along.
const callbackPositions = new Map([
  ['from', [1]],
  ['groupBy', [1]],
  ['replace', [1]],
  ['replaceAll', [1]],
  ['then', [0, 1]],
]);
// `race` and `any` can settle while other work is still pending.
const promiseAggregationMethods = new Set(['all', 'allSettled']);
const promiseAggregationOwner = /^PromiseConstructor$/;
// React functions that run a callback before they return, with the modules that export them.
const synchronousCallbackExports = new Map([
  ['startTransition', ['react', 'preact/compat']],
  ['flushSync', ['react-dom', 'preact/compat']],
  ['unstable_batchedUpdates', ['react-dom', 'react-native', 'preact/compat']],
]);

// The call an inline function is passed to, through any parentheses and type syntax around the function.
function callReceivingCallback(node: Node): CallExpression | undefined {
  if (!ts.isArrowFunction(node) && !ts.isFunctionExpression(node)) return;
  const argument = outermostWrapper(node);
  const call = argument.parent;
  if (!ts.isCallExpression(call) || !call.arguments.some((candidate) => candidate === argument)) return;
  return call;
}

function isCallbackArgument(node: Node): boolean {
  return callReceivingCallback(node) !== undefined;
}

function isGenerator(callback: Node): boolean {
  return ts.isFunctionExpression(callback) && Boolean(callback.asteriskToken);
}

function isAsync(callback: Node): boolean {
  if (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback)) return false;
  return Boolean(callback.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword));
}

function memberNode(access: AccessExpression): Node {
  return ts.isPropertyAccessExpression(access) ? access.name : access.argumentExpression;
}

function isConstVariable(identifier: Identifier, checker: CheckerAdapter): boolean {
  const declaration = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
  return Boolean(declaration && ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const);
}

const originsByChecker = new WeakMap<CheckerAdapter, WeakMap<SymbolAdapter, SymbolAdapter>>();

// `const alias = queue` names the same object when `queue` is a `const` too, so both lead to one binding. A binding
// that may be reassigned is not followed.
function originSymbol(identifier: Identifier, checker: CheckerAdapter): SymbolAdapter | undefined {
  let origins = originsByChecker.get(checker);
  if (!origins) originsByChecker.set(checker, (origins = new WeakMap()));
  const aliases = new Set<SymbolAdapter>();
  let current = identifier;
  let symbol = checker.getSymbolAtLocation(current);
  while (symbol && !origins.has(symbol) && !aliases.has(symbol)) {
    aliases.add(symbol);
    const initializer = constInitializer(current, checker);
    if (!initializer || !ts.isIdentifier(initializer) || !isConstVariable(initializer, checker)) break;
    current = initializer;
    symbol = checker.getSymbolAtLocation(current);
  }
  const origin = symbol && (origins.get(symbol) ?? symbol);
  if (origin) for (const alias of aliases) origins.set(alias, origin);
  return origin;
}

function constValue(symbol: SymbolAdapter | undefined): Expression | undefined {
  const declaration = symbol?.declarations?.[0];
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return;
  return unwrapExpression(declaration.initializer);
}

// Only own data from a local const object literal identifies a nested receiver. A getter can return a different
// object each time, and a computed or inherited field is not known here.
function ownDataPath(
  root: SymbolAdapter,
  fields: string[],
  checker: CheckerAdapter,
): { value: Expression | undefined } | undefined {
  let value = constValue(root);
  for (const field of fields) {
    if (!value || !ts.isObjectLiteralExpression(value)) return;
    const property = effectiveProperty(value, field, { guardSpreadGetters: true });
    if (!property || property === 'unknown') return;
    if (ts.isPropertyAssignment(property)) value = unwrapExpression(property.initializer);
    else if (ts.isShorthandPropertyAssignment(property))
      value = constValue(checker.getShorthandAssignmentValueSymbol(property));
    else return;
  }
  return { value };
}

function memberPath(
  access: AccessExpression,
  checker: CheckerAdapter,
): { root: SymbolAdapter; path: string[] } | undefined {
  const member = staticMemberName(access);
  if (member === undefined) return;
  const fields: string[] = [];
  let receiver = unwrapExpression(access.expression);
  while (isAccess(receiver)) {
    const field = staticMemberName(receiver);
    if (field === undefined) return;
    fields.push(field);
    receiver = unwrapExpression(receiver.expression);
  }
  if (!ts.isIdentifier(receiver)) return;
  const root = originSymbol(receiver, checker);
  if (!root) return;
  fields.reverse();
  if (fields.length && !ownDataPath(root, fields, checker)) return;
  return { root, path: [...fields, member] };
}

// Preserve each assigned path and the writes that might override it.
type AssignedMembers = Map<string, BinaryExpression[]>;
const assignedMembersByChecker = new WeakMap<CheckerAdapter, WeakMap<SourceFile, Map<object, AssignedMembers>>>();

function assignedMembers(sourceFile: SourceFile, checker: CheckerAdapter): Map<object, AssignedMembers> {
  let membersByFile = assignedMembersByChecker.get(checker);
  if (!membersByFile) assignedMembersByChecker.set(checker, (membersByFile = new WeakMap()));
  const cached = membersByFile.get(sourceFile);
  if (cached) return cached;
  const assigned = new Map<object, AssignedMembers>();
  walkNodes(sourceFile, (node: Node) => {
    if (!ts.isBinaryExpression(node) || node.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
    const target = unwrapExpression(node.left);
    if (!isAccess(target)) return;
    const member = memberPath(target, checker);
    if (!member) return;
    let members = assigned.get(member.root);
    if (!members) assigned.set(member.root, (members = new Map()));
    const key = JSON.stringify(member.path);
    let writes = members.get(key);
    if (!writes) members.set(key, (writes = []));
    writes.push(node);
  });
  membersByFile.set(sourceFile, assigned);
  return assigned;
}

function isAssignedMember(access: AccessExpression, checker: CheckerAdapter): boolean {
  const member = memberPath(access, checker);
  if (!member) return false;
  const { root, path } = member;
  const members = assignedMembers(access.getSourceFile(), checker).get(root);
  if (!members) return false;
  const writes = members.get(JSON.stringify(path));
  if (!writes) return false;
  const callee = outermostWrapper(access);
  const call = callee.parent;
  // The callee is already resolved when an argument writes the member.
  const overrides =
    ts.isCallExpression(call) && call.expression === callee
      ? writes.filter((write) => write.pos < callee.end || write.end > call.end)
      : writes;
  const hasPriorOverride = () =>
    overrides.length > 0 ||
    (overrides.length < writes.length &&
      ts.isCallExpression(call) &&
      argumentOverridePersists(
        outermostWrapper(call).parent,
        writes,
        ownDataPath(root, path.slice(0, -1), checker)?.value,
        checker,
      ));
  if (path.length === 1) return hasPriorOverride();
  const use = ts.findAncestor(access, (node) => (ts.isFunctionLike(node) ? 'quit' : ts.isStatement(node)));
  if (!use) return hasPriorOverride();
  let replacement: ExpressionStatement | undefined;
  for (let i = 1; i < path.length; i++) {
    const writes = members.get(JSON.stringify(path.slice(0, i))) ?? [];
    for (const write of writes) {
      const statement = outermostWrapper(write).parent;
      if (
        ts.isExpressionStatement(statement) &&
        statement.parent === use.parent &&
        statement.end <= use.pos &&
        (!replacement || statement.end > replacement.end)
      )
        replacement = statement;
    }
  }
  if (!replacement) return hasPriorOverride();
  // A standalone replacement before this use clears earlier overrides on this execution path, including conditional
  // ones. An assignment in another function does not share that source order.
  const owner = ts.findAncestor(use, ts.isFunctionLike);
  const replacementEnd = replacement.end;
  return overrides.some(
    (write) =>
      (write.pos >= replacementEnd && write.pos < use.end) || ts.findAncestor(write, ts.isFunctionLike) !== owner,
  );
}

// The checker resolves a bracket key only when the literal itself is the argument, so a wrapped key such as
// `['push' as const]` is looked up on the receiver's type.
function memberSymbol(access: AccessExpression, checker: CheckerAdapter) {
  const member = memberNode(access);
  const name = staticMemberName(access);
  if (ts.isPropertyAccessExpression(access) || unwrapExpression(member) === member || name === undefined)
    return checker.getSymbolAtLocation(member);
  const receiver = checker.getNonNullableType(checker.getTypeAtLocation(access.expression));
  return checker.getPropertyOfType(receiver, name);
}

// A member that the default library declares on `owner`, unless the file assigns that member itself: a typed receiver
// still resolves to the library declaration after the replacement. Untyped code gives a member no declaration, so its
// name is trusted unless the caller requires library evidence; a member declared anywhere else is not.
function isBuiltInMember(
  access: AccessExpression,
  owner: RegExp,
  checker: CheckerAdapter,
  requiresDeclaration = false,
): boolean {
  if (isAssignedMember(access, checker)) return false;
  const declarations = memberSymbol(access, checker)?.declarations ?? [];
  if (requiresDeclaration && !declarations.length) return false;
  return declarations.every(
    (declaration: Node) =>
      ts.isInterfaceDeclaration(declaration.parent) &&
      owner.test(declaration.parent.name.text) &&
      isDefaultLibrary(checker, declaration.getSourceFile()),
  );
}

// A call of one of `methods` that is a built-in member of `owner`.
function isBuiltInMethodCall(
  call: CallExpression,
  methods: Set<string>,
  owner: RegExp,
  checker: CheckerAdapter,
): boolean {
  const callee = unwrapExpression(call.expression);
  if (!isAccess(callee) || !methods.has(staticMemberName(callee) ?? '')) return false;
  return isBuiltInMember(callee, owner, checker);
}

// A call of one of `methods` on the built-in `Promise` constructor.
function isPromiseConstructorCall(call: CallExpression, methods: Set<string>, checker: CheckerAdapter): boolean {
  const callee = unwrapExpression(call.expression);
  if (!isAccess(callee)) return false;
  const receiver = unwrapExpression(callee.expression);
  if (!ts.isIdentifier(receiver) || receiver.text !== 'Promise') return false;
  return isBuiltInMethodCall(call, methods, promiseAggregationOwner, checker);
}

function isPromiseAggregation(call: CallExpression, checker: CheckerAdapter): boolean {
  return isPromiseConstructorCall(call, promiseAggregationMethods, checker);
}

// A spread can shift every argument after it, so their positions are unknown.
function fixedArgumentAt(call: CallExpression, position: number): Expression | undefined {
  for (let i = 0; i <= position; i++) {
    const argument = call.arguments[i];
    if (!argument || ts.isSpreadElement(argument)) return;
    if (i === position) return unwrapExpression(argument);
  }
}

function isInvokedArgument(callback: Node, call: CallExpression): boolean {
  const callee = unwrapExpression(call.expression);
  const method = isAccess(callee) ? staticMemberName(callee) : undefined;
  const positions = callbackPositions.get(method ?? '') ?? [0];
  return positions.some((position) => fixedArgumentAt(call, position) === callback);
}

// The `.then`, `.catch` or `.finally` call a callback is passed to.
function promiseStepOf(callback: Node, checker: CheckerAdapter): CallExpression | undefined {
  const call = callReceivingCallback(callback);
  if (!call || !isInvokedArgument(callback, call)) return;
  return isBuiltInMethodCall(call, promiseStepMethods, promiseOwner, checker) ? call : undefined;
}

// The promise a callback runs after on success. A rejection handler, or `finally`, may run before that work has.
function fulfilledReceiverOf(callback: Node, checker: CheckerAdapter): Expression | undefined {
  const step = promiseStepOf(callback, checker);
  if (!step) return;
  const callee = unwrapExpression(step.expression);
  if (!isAccess(callee)) return;
  const method = staticMemberName(callee);
  if (method !== 'then' || fixedArgumentAt(step, 0) !== callback) return;
  return unwrapExpression(callee.expression);
}

// The promise whose rejection invokes this handler.
function rejectedReceiverOf(callback: Node, checker: CheckerAdapter): Expression | undefined {
  const step = promiseStepOf(callback, checker);
  if (!step) return;
  const callee = unwrapExpression(step.expression);
  if (!isAccess(callee)) return;
  const method = staticMemberName(callee);
  const handler =
    method === 'catch' ? fixedArgumentAt(step, 0) : method === 'then' ? fixedArgumentAt(step, 1) : undefined;
  if (handler !== callback) return;
  return unwrapExpression(callee.expression);
}

// Array methods that run their callback only for elements of the array they are called on.
const elementCallbackMethods = new Set(
  [...synchronousCallbackMethods].filter((method) => !['from', 'replace', 'replaceAll'].includes(method)),
);

const replacementMethods = new Set(['replace', 'replaceAll']);
const stringOwner = /^String$/;

// A literal search that its literal string does not contain has no match to call a replacement for.
function searchCannotMatch(call: CallExpression, receiver: Expression, checker: CheckerAdapter): boolean {
  const search = call.arguments[0] && unwrapExpression(call.arguments[0]);
  if (!ts.isStringLiteralLike(receiver) || !search || !ts.isStringLiteralLike(search)) return false;
  if (receiver.text.includes(search.text)) return false;
  return isBuiltInMethodCall(call, replacementMethods, stringOwner, checker);
}

// A callback of a method called on a literal `[]` has no element to run for. Any other list may have one. A string
// replacement runs only for a match.
function isNeverCalled(callback: Node, checker: CheckerAdapter): boolean {
  const fulfilled = fulfilledReceiverOf(callback, checker);
  if (fulfilled && ts.isCallExpression(fulfilled) && isPromiseConstructorCall(fulfilled, promiseRejectMethods, checker))
    return true;
  const call = callReceivingCallback(callback);
  if (!call || !isInvokedArgument(callback, call)) return false;
  const callee = unwrapExpression(call.expression);
  if (!isAccess(callee)) return false;
  const receiver = unwrapExpression(callee.expression);
  if (!ts.isArrayLiteralExpression(receiver)) return searchCannotMatch(call, receiver, checker);
  if (receiver.elements.length > 0) return false;
  return isBuiltInMethodCall(call, elementCallbackMethods, synchronousCallbackOwner, checker);
}

function literalForEachReceiver(call: CallExpression, checker: CheckerAdapter) {
  if (call.flags & ts.NodeFlags.OptionalChain) return;
  const callee = unwrapExpression(call.expression);
  if (!isAccess(callee) || callee.flags & ts.NodeFlags.OptionalChain) return;
  const receiver = unwrapExpression(callee.expression);
  if (
    ts.isArrayLiteralExpression(receiver) &&
    isBuiltInMethodCall(call, arrayForEachMethods, synchronousCallbackOwner, checker)
  )
    return receiver;
}

function isPresentElement(element: Node): boolean {
  return !ts.isOmittedExpression(element) && !ts.isSpreadElement(element);
}

// A built-in forEach over a literal containing an element calls its first argument before returning normally.
function isCertainSynchronousCallback(callback: Node, checker: CheckerAdapter): boolean {
  const call = callReceivingCallback(callback);
  if (!call || !isInvokedArgument(callback, call)) return false;
  return literalForEachReceiver(call, checker)?.elements.some(isPresentElement) ?? false;
}

// Once the only callback returns, this forEach has no more elements to read or callbacks to invoke.
function finishesAfterSingleForEachCallback(node: Node, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(node)) return false;
  const callback = unwrapExpression(node.arguments[0]);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return false;
  const receiver = literalForEachReceiver(node, checker);
  return (
    receiver?.elements.length === 1 &&
    isPresentElement(receiver.elements[0]) &&
    !isGenerator(callback) &&
    !isAsync(callback)
  );
}

// A promise reaction or an `async` function may not have run when the code written after it does.
function mayRunAfterSiblings(callback: Node, checker: CheckerAdapter): boolean {
  return isAsync(callback) || Boolean(promiseStepOf(callback, checker));
}

function suspends(node: Node): boolean {
  if (ts.isAwaitExpression(node)) return true;
  return !ts.isFunctionLike(node) && Boolean(ts.forEachChild(node, (child) => suspends(child) || undefined));
}

// The leading expression, variable and `return` statements that run before anything can suspend. A branch, loop, block
// or `throw` ends this prefix instead of being interpreted.
function plainPrefix(body: Block): Statement[] {
  const prefix: Statement[] = [];
  for (const statement of body.statements) {
    const isPlain =
      ts.isExpressionStatement(statement) || ts.isVariableStatement(statement) || ts.isReturnStatement(statement);
    if (!isPlain || suspends(statement)) break;
    prefix.push(statement);
    if (ts.isReturnStatement(statement)) break;
  }
  return prefix;
}

// The end of what an `async` function surely runs before its caller continues: a concise body, or its plain prefix.
// A promise reaction runs nothing before its caller continues.
function synchronousPrefixEnd(callback: Node, checker: CheckerAdapter): Node | undefined {
  if (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback)) return;
  if (!isAsync(callback) || promiseStepOf(callback, checker)) return;
  const { body } = callback;
  if (!ts.isBlock(body)) return suspends(body) ? undefined : body;
  return plainPrefix(body).at(-1);
}

// What an expression surely reaches, in order, before it first waits: the operands of a comma, up to and including
// what the first `await` waits for.
function evaluatedBeforeWaiting(expression: Expression): Expression[] {
  const operation = unwrapExpression(expression);
  if (ts.isBinaryExpression(operation) && operation.operatorToken.kind === ts.SyntaxKind.CommaToken) {
    const left = evaluatedBeforeWaiting(operation.left);
    return suspends(operation.left) ? left : [...left, ...evaluatedBeforeWaiting(operation.right)];
  }
  if (ts.isAwaitExpression(operation)) return evaluatedBeforeWaiting(operation.expression);
  return suspends(operation) ? [] : [operation];
}

type Evaluation = Expression | VariableDeclaration;

// The plain prefix, and the statement after it, which runs up to its first suspension.
function statementsUntilWaiting(body: Block): Statement[] {
  const prefix = plainPrefix(body);
  const next = body.statements[prefix.length];
  const returned = prefix.some((statement) => ts.isReturnStatement(statement));
  return next && !returned && suspends(next) ? [...prefix, next] : prefix;
}

// Keep initializer operands up to the first wait or binding pattern.
function declarationPrefix(declarations: readonly VariableDeclaration[]): Evaluation[] {
  const boundary = declarations.findIndex((declaration) => !ts.isIdentifier(declaration.name) || suspends(declaration));
  const declaration = declarations[boundary];
  if (!declaration) return [...declarations];
  const { initializer, name } = declaration;
  const prefix: Evaluation[] = declarations.slice(0, boundary);
  if (initializer) prefix.push(...evaluatedBeforeWaiting(initializer));
  // The pattern remains a barrier to later declarations and statements.
  if (!ts.isIdentifier(name)) prefix.push(declaration);
  return prefix;
}

// The expressions and declarations an inline callback evaluates, in order, for as long as none of them throws.
function leadingEvaluations(argument: Expression | undefined): Evaluation[] {
  const callback = argument && unwrapExpression(argument);
  if (!callback || (!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback))) return [];
  if (isGenerator(callback)) return [];
  // A default or pattern parameter runs before the body, where it can write or throw.
  if (callback.parameters.some((parameter) => parameter.initializer || !ts.isIdentifier(parameter.name))) return [];
  const { body } = callback;
  if (!ts.isBlock(body)) return evaluatedBeforeWaiting(body);
  return statementsUntilWaiting(body).flatMap((statement): Evaluation[] => {
    if (ts.isVariableStatement(statement)) return declarationPrefix(statement.declarationList.declarations);
    if (!ts.isExpressionStatement(statement) && !ts.isReturnStatement(statement)) return [];
    return statement.expression ? evaluatedBeforeWaiting(statement.expression) : [];
  });
}

function isEmptyResolve(promise: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(promise) || promise.arguments.length > 0) return false;
  return isPromiseConstructorCall(promise, new Set(['resolve']), checker);
}

// The promise a `.then`, `.catch` or `.finally` call is chained on, and what it surely evaluates before it settles:
// a `finally` callback, or a `then` callback straight after `Promise.resolve()`. Any other callback may be skipped.
function promiseStepSettlement(
  promise: Node,
  checker: CheckerAdapter,
): { receiver: Expression; evaluated: Evaluation[] } | undefined {
  if (!ts.isCallExpression(promise) || !isBuiltInMethodCall(promise, promiseStepMethods, promiseOwner, checker)) return;
  const callee = unwrapExpression(promise.expression);
  if (!isAccess(callee)) return;
  const method = staticMemberName(callee);
  const receiver = unwrapExpression(callee.expression);
  const alwaysRuns = method === 'finally' || (method === 'then' && isEmptyResolve(receiver, checker));
  return { receiver, evaluated: alwaysRuns ? leadingEvaluations(promise.arguments[0]) : [] };
}

// The promise a `.then`, `.catch` or `.finally` callback is chained on.
function chainedReceiverOf(callback: Node, checker: CheckerAdapter): Expression | undefined {
  const step = promiseStepOf(callback, checker);
  const callee = step && unwrapExpression(step.expression);
  return callee && isAccess(callee) ? unwrapExpression(callee.expression) : undefined;
}

// Whether `node` is what a member is read from, as in `load().then`.
function isMemberReceiver(node: Node): boolean {
  const value = outermostWrapper(node);
  return isAccess(value.parent) && value.parent.expression === value;
}

// `node` together with the parentheses and type syntax around it.
function outermostWrapper(node: Node): Node {
  let current = node;
  while (unwrapExpression(current.parent) === node) current = current.parent;
  return current;
}

// The function whose result is `value`, either as a concise arrow body or through `return`.
function functionReturning(value: Node): Node | undefined {
  const parent = value.parent;
  if (ts.isArrowFunction(parent)) return parent.body === value ? parent : undefined;
  return ts.isReturnStatement(parent) ? ts.findAncestor(parent, ts.isFunctionLike) : undefined;
}

type NodeTest = (node: Node, checker: CheckerAdapter) => boolean;

// Every callback in a promise chain or list asks about the same ancestors, so each node is classified once.
function cachedPerNode(classify: NodeTest): NodeTest {
  const answersByChecker = new WeakMap<CheckerAdapter, WeakMap<Node, boolean>>();
  return (node, checker) => {
    let answers = answersByChecker.get(checker);
    if (!answers) answersByChecker.set(checker, (answers = new WeakMap()));
    let answer = answers.get(node);
    if (answer === undefined) answers.set(node, (answer = classify(node, checker)));
    return answer;
  };
}

export function statementAwait(statement: Statement): Expression | undefined {
  if (ts.isVariableStatement(statement))
    return unwrapExpression(statement.declarationList.declarations[0]?.initializer);
  if (ts.isExpressionStatement(statement) || ts.isReturnStatement(statement))
    return unwrapExpression(statement.expression);
}

// `const tasks = ...; await Promise.all(tasks);`. Only the very next statement is accepted, so no other statement runs
// between creating the promises and waiting for them.
function isAwaitedByNextStatement(declaration: Node, checker: CheckerAdapter): boolean {
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  const list = declaration.parent;
  if (!ts.isVariableDeclarationList(list) || (list.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const)
    return false;
  // A later declarator of the same statement would run before the wait.
  if (list.declarations[list.declarations.length - 1] !== declaration) return false;
  const statement = list.parent;
  const block = statement.parent;
  if (!ts.isVariableStatement(statement) || !ts.isBlock(block)) return false;
  const next = block.statements[block.statements.indexOf(statement) + 1];
  if (!next) return false;
  const awaited = statementAwait(next);
  if (!awaited || !ts.isAwaitExpression(awaited)) return false;
  const aggregation = unwrapExpression(awaited.expression);
  if (!ts.isCallExpression(aggregation) || !isPromiseAggregation(aggregation, checker)) return false;
  const argument = aggregation.arguments[0] && unwrapExpression(aggregation.arguments[0]);
  if (!argument || !ts.isIdentifier(argument)) return false;
  const symbol = checker.getSymbolAtLocation(argument);
  return !!symbol && symbol === checker.getSymbolAtLocation(declaration.name);
}

// Whether the code reaches an `await` that cannot finish before this list of promises has.
const isAwaitedList = cachedPerNode((list, checker) => {
  const value = outermostWrapper(list);
  const parent = value.parent;
  if (ts.isVariableDeclaration(parent) && parent.initializer === value)
    return isAwaitedByNextStatement(parent, checker);
  if (ts.isSpreadElement(parent))
    return ts.isArrayLiteralExpression(parent.parent) && isAwaitedList(parent.parent, checker);
  if (!ts.isCallExpression(parent) || parent.arguments[0] !== value) return false;
  return isPromiseAggregation(parent, checker) && isAwaitedPromise(parent, checker);
});

// Whether the code waits for this promise: directly, through `.then`, or as one of an awaited `Promise.all`. A promise
// handed to any other function may be ignored by it.
const isAwaitedPromise = cachedPerNode((promise, checker) => {
  const value = outermostWrapper(promise);
  const parent = value.parent;
  if (ts.isAwaitExpression(parent)) return true;
  if (ts.isArrayLiteralExpression(parent)) return isAwaitedList(parent, checker);
  if (isAccess(parent) && parent.expression === value) {
    const method = outermostWrapper(parent);
    const step = method.parent;
    if (!ts.isCallExpression(step) || step.expression !== method) return false;
    return isBuiltInMethodCall(step, promiseStepMethods, promiseOwner, checker) && isAwaitedPromise(step, checker);
  }
  // `ids.map((id) => load(id).then(...))` puts the promise in the mapped list, and `.then(() => load())` waits for the
  // promise its callback returns.
  const callback = functionReturning(value);
  // A generator's `return` ends its iterator; the call it was passed to never receives the value.
  if (!callback || isGenerator(callback)) return false;
  const call = callReceivingCallback(callback);
  if (!call || !isInvokedArgument(callback, call)) return false;
  if (isBuiltInMethodCall(call, promiseStepMethods, promiseOwner, checker)) return isAwaitedPromise(call, checker);
  return isAwaitedMapping(call, checker);
});

function isAwaitedMapping(call: CallExpression, checker: CheckerAdapter): boolean {
  return (
    isBuiltInMethodCall(call, listMappingMethods, synchronousCallbackOwner, checker) && isAwaitedList(call, checker)
  );
}

// `await (async () => {})()` finishes the function before the caller continues.
function isAwaitedAsyncInvocation(node: Node, checker: CheckerAdapter): boolean {
  if (!isAsync(node) || isGenerator(node)) return false;
  const invocation = immediateInvocation(node);
  return Boolean(invocation && ts.isCallExpression(invocation) && isAwaitedPromise(invocation, checker));
}

// `const [pending, startTransition] = useTransition()` runs its callback at once, like the `react` export.
function isTransitionStarter(callee: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(callee)) return false;
  const element = checker.getSymbolAtLocation(callee)?.declarations?.[0];
  if (!element || !ts.isBindingElement(element) || !ts.isArrayBindingPattern(element.parent)) return false;
  const declaration = element.parent.parent;
  if (element.parent.elements[1] !== element || !ts.isVariableDeclaration(declaration)) return false;
  if ((declaration.parent.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const) return false;
  const initializer = declaration.initializer && unwrapExpression(declaration.initializer);
  if (!initializer || !ts.isCallExpression(initializer)) return false;
  return importedName(initializer.expression, checker, REACT_MODULES) === 'useTransition';
}

// Whether the callback has finished when the caller continues. Only built-in and React functions are known to do that:
// a local `startTransition` or a stream's own `map` may keep the callback for later.
function finishesBeforeCallerContinues(callback: Node, checker: CheckerAdapter): boolean {
  const call = callReceivingCallback(callback);
  // Calling a generator runs none of its body.
  if (!call || isGenerator(callback) || !isInvokedArgument(callback, call)) return false;
  if (isBuiltInMethodCall(call, promiseStepMethods, promiseOwner, checker)) return isAwaitedPromise(call, checker);
  // An async callback returns at its first `await`; only waiting for the mapped promises finishes it.
  if (isAsync(callback)) return isAwaitedMapping(call, checker);
  if (isBuiltInMethodCall(call, synchronousCallbackMethods, synchronousCallbackOwner, checker)) return true;
  const callee = unwrapExpression(call.expression);
  if (
    isAccess(callee) &&
    staticMemberName(callee) === 'groupBy' &&
    isBuiltInMember(callee, groupingOwner, checker, true)
  )
    return true;
  if (isTransitionStarter(callee, checker)) return true;
  return [...synchronousCallbackExports].some(([name, modules]) => importedName(callee, checker, modules) === name);
}

export {
  callReceivingCallback,
  chainedReceiverOf,
  finishesBeforeCallerContinues,
  finishesAfterSingleForEachCallback,
  fulfilledReceiverOf,
  isAsync,
  isAwaitedAsyncInvocation,
  isBuiltInMember,
  isCallbackArgument,
  isCertainSynchronousCallback,
  isMemberReceiver,
  isNeverCalled,
  isPromiseAggregation,
  isPromiseConstructorCall,
  mayRunAfterSiblings,
  memberSymbol,
  outermostWrapper,
  promiseStepOf,
  promiseStepSettlement,
  rejectedReceiverOf,
  synchronousPrefixEnd,
};
