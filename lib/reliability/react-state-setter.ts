// Which calls are `useState` setters, and which bindings a file writes again.
import { ts } from '../shared/analysis/compiler.js';
import { REACT_MODULES, importedName } from '../performance/frontend/frontend-helpers.js';
import { immediateInvocation, staticMemberName, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import {
  callReceivingCallback,
  finishesBeforeCallerContinues,
  isAsync,
  isCallbackArgument,
  isPromiseAggregation,
  isPromiseConstructorCall,
  outermostWrapper,
  promiseStepOf,
} from './callback-completion.js';
import { assignmentStatementOf } from './react-effect-bindings.js';
import { walkNodes } from './walk.js';
import { isAccess, withoutParentheses } from './source-helpers.js';
import type { CallExpression, Expression, Identifier, Node, SourceFile } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';
import { isAsyncFunction, isLoopStatement } from '../shared/analysis/ast-helpers.js';

export interface StateSetter {
  initialValue: Expression | undefined;
  setterSymbol: object;
  stateSymbol: object | undefined;
}

// `const [items, setItems] = useState(...)` -> the symbols of `items` and `setItems`.
function stateSetterOf(declaration: Node, checker: CheckerAdapter): StateSetter | undefined {
  if (!ts.isVariableDeclaration(declaration) || !ts.isArrayBindingPattern(declaration.name)) return;
  const initializer = declaration.initializer && withoutParentheses(declaration.initializer);
  if (!initializer || !ts.isCallExpression(initializer)) return;
  if (importedName(initializer.expression, checker, REACT_MODULES) !== 'useState') return;
  const [stateElement, setterElement] = declaration.name.elements;
  if (!setterElement || !ts.isBindingElement(setterElement) || !ts.isIdentifier(setterElement.name)) return;
  const setterSymbol = checker.getSymbolAtLocation(setterElement.name);
  if (!setterSymbol) return;
  const stateName = stateElement && ts.isBindingElement(stateElement) ? stateElement.name : undefined;
  const stateSymbol = stateName && ts.isIdentifier(stateName) ? checker.getSymbolAtLocation(stateName) : undefined;
  return { setterSymbol, stateSymbol, initialValue: initializer.arguments[0] };
}

// Identifiers a file assigns to, by name. Kept per file so each call does not walk the whole file again; symbols are
// resolved on lookup because they belong to one checker.
const assignedNamesByFile = new WeakMap<SourceFile, Map<string, Identifier[]>>();

function assignedIdentifiers(sourceFile: SourceFile): Map<string, Identifier[]> {
  const cached = assignedNamesByFile.get(sourceFile);
  if (cached) return cached;
  const assigned = new Map<string, Identifier[]>();
  walkNodes(sourceFile, (node: Node) => {
    if (!ts.isIdentifier(node) || !ts.isAssignmentTarget(node)) return;
    const named = assigned.get(node.text);
    if (named) named.push(node);
    else assigned.set(node.text, [node]);
  });
  assignedNamesByFile.set(sourceFile, assigned);
  return assigned;
}

// In a loop around both, source order does not show which runs first: the next pass starts over.
function sharesLoop(first: Node, second: Node): boolean {
  return Boolean(
    ts.findAncestor(first, (node) => isLoopStatement(node) && node.pos <= second.pos && second.end <= node.end),
  );
}

// A binding this file declares once and never writes holds one value. An import is a live view of another module.
function isStableBinding(name: Identifier, checker: CheckerAdapter): boolean {
  const symbol = checker.getSymbolAtLocation(name);
  const [declaration, ...redeclarations] = symbol?.declarations ?? [];
  if (!declaration || redeclarations.length > 0 || declaration.getSourceFile() !== name.getSourceFile()) return false;
  if (ts.isImportSpecifier(declaration) || ts.isImportClause(declaration) || ts.isNamespaceImport(declaration))
    return false;
  if (ts.isImportEqualsDeclaration(declaration)) return false;
  const writes = assignedIdentifiers(name.getSourceFile()).get(name.text) ?? [];
  return !writes.some((target) => writtenSymbol(target, checker) === symbol);
}

// A write cannot have replaced the setter yet when it is a later statement of a block that is running the call.
function isWrittenAfter(call: CallExpression, target: Identifier): boolean {
  const statement = assignmentStatementOf(target, ts.findAncestor(call, ts.isFunctionLike));
  if (!statement || !ts.isBlock(statement.parent) || sharesLoop(call, target)) return false;
  return Boolean(ts.findAncestor(call, (node) => node.parent === statement.parent && node.end <= statement.pos));
}

function writtenSymbol(target: Identifier, checker: CheckerAdapter): object | undefined {
  return ts.isShorthandPropertyAssignment(target.parent) && target.parent.name === target
    ? checker.getShorthandAssignmentValueSymbol(target.parent)
    : checker.getSymbolAtLocation(target);
}

// The `useState` setter is a function, so `||=` and `??=` leave it in place for as long as the binding still holds it.
// Every other write is checked on its own, so one that already replaced the setter still counts.
function keepsFunctionValue(target: Identifier): boolean {
  const assignment = ts.findAncestor(target, ts.isBinaryExpression);
  if (!assignment || unwrapExpression(assignment.left) !== target) return false;
  const operator = assignment.operatorToken.kind;
  return operator === ts.SyntaxKind.BarBarEqualsToken || operator === ts.SyntaxKind.QuestionQuestionEqualsToken;
}

// Whether each run of `block` that goes on past the statement holding `call` has made the call.
function isAlwaysCalledIn(call: CallExpression, block: Node): boolean {
  const stopped = ts.findAncestor(call.parent, (node) => {
    if (node === block) return true;
    if (ts.isBinaryExpression(node)) return node.operatorToken.kind !== ts.SyntaxKind.CommaToken;
    return !(
      ts.isBlock(node) ||
      ts.isExpressionStatement(node) ||
      ts.isVariableStatement(node) ||
      ts.isVariableDeclarationList(node) ||
      ts.isVariableDeclaration(node) ||
      ts.isAwaitExpression(node) ||
      ts.isVoidExpression(node) ||
      ts.isParenthesizedExpression(node)
    );
  });
  return stopped === block;
}

// The direct calls of a function through the name it is declared with, or where it is written.
function directCallsOf(callee: Node, checker: CheckerAdapter): Node[] {
  const holder = ts.isFunctionDeclaration(callee) ? callee : callee.parent;
  if (!ts.isFunctionDeclaration(holder) && !ts.isVariableDeclaration(holder)) return [];
  const { name } = holder;
  if (!name || !ts.isIdentifier(name)) return [];
  const symbol = checker.getSymbolAtLocation(name);
  const calls: Node[] = [];
  walkNodes(name.getSourceFile(), (node: Node) => {
    if (!ts.isCallExpression(node) || !ts.isIdentifier(node.expression) || node.expression.text !== name.text) return;
    if (checker.getSymbolAtLocation(node.expression) === symbol) calls.push(node);
  });
  return calls;
}

// Whether the file shows the function around `node` running again within one run of `owner`, each of which makes new
// bindings of what it declares: a second call, a call in a loop, or a direct self-call. A function the file only hands
// on, such as an event handler, is not counted: its first run may still call the original setter.
function isShownToRepeat(node: Node, owner: Node | undefined, checker: CheckerAdapter): boolean {
  const visited = new Set<Node>();
  let current = node;
  while (true) {
    const enclosing = ts.findAncestor(current.parent, ts.isFunctionLike);
    if (!enclosing || enclosing === owner) return false;
    // A cycle in the call graph can run entirely on paths that bypass the setter replacement.
    if (visited.has(enclosing)) return false;
    visited.add(enclosing);
    const [call, ...others] = directCallsOf(enclosing, checker);
    if (!call) return false;
    if (others.length > 0 || (enclosing.pos <= call.pos && call.end <= enclosing.end)) return true;
    if (ts.findAncestor(call, (outer) => (ts.isFunctionLike(outer) ? 'quit' : isLoopStatement(outer)))) return true;
    current = call;
  }
}

// A later write cannot have run before `call` in the same run. An earlier run may have skipped the call and still made
// the write, unless every run that writes has made the call first.
function isReplacedOnlyAfter(
  call: CallExpression,
  target: Identifier,
  declaration: Node,
  checker: CheckerAdapter,
): boolean {
  if (!isWrittenAfter(call, target)) return false;
  const block = assignmentStatementOf(target, ts.findAncestor(call, ts.isFunctionLike))?.parent;
  if (block && isAlwaysCalledIn(call, block)) return true;
  return !isShownToRepeat(call, ts.findAncestor(declaration, ts.isFunctionLike), checker);
}

// A `let` or `var` setter that may be replaced before `call` runs is not trusted to be the `useState` setter.
// A redeclared `var` has more than one declaration on its symbol.
function keepsSetter(declaration: Node, call: CallExpression, setter: Identifier, checker: CheckerAdapter): boolean {
  if ((declaration.parent.flags & ts.NodeFlags.BlockScoped) === ts.NodeFlags.Const) return true;
  const symbol = checker.getSymbolAtLocation(setter);
  if (symbol?.declarations?.length !== 1) return false;
  const writes = assignedIdentifiers(declaration.getSourceFile()).get(setter.text) ?? [];
  return writes.every(
    (target) =>
      writtenSymbol(target, checker) !== symbol ||
      keepsFunctionValue(target) ||
      isReplacedOnlyAfter(call, target, declaration, checker),
  );
}

// Whether `callback` may have suspended before `call`: an `await` comes first, or a loop leads from one back to it.
function followsSuspension(call: CallExpression, callback: Node): boolean {
  const suspendsFirst = (node: Node): true | undefined => {
    if (ts.isFunctionLike(node)) return;
    const isSuspension = ts.isAwaitExpression(node) || (ts.isForOfStatement(node) && Boolean(node.awaitModifier));
    if (isSuspension && (node.end <= call.pos || sharesLoop(node, call))) return true;
    return ts.forEachChild(node, suspendsFirst);
  };
  return Boolean(ts.forEachChild(callback, suspendsFirst));
}

// The built-in `Promise.all([...])` or `allSettled` call that lists `value` in a literal array.
function aggregationListing(value: Node, checker: CheckerAdapter): CallExpression | undefined {
  const list = value.parent;
  if (!ts.isArrayLiteralExpression(list)) return;
  const argument = outermostWrapper(list);
  const call = argument.parent;
  if (!ts.isCallExpression(call) || call.arguments[0] !== argument) return;
  return isPromiseAggregation(call, checker) ? call : undefined;
}

// Where control can move to a `catch`. A loop may fail on a later pass, after what its body has written.
function mayThrow(node: Node): boolean {
  return (
    ts.isCallExpression(node) ||
    ts.isNewExpression(node) ||
    ts.isTaggedTemplateExpression(node) ||
    ts.isAwaitExpression(node) ||
    ts.isYieldExpression(node) ||
    ts.isThrowStatement(node) ||
    isLoopStatement(node)
  );
}

function isInTry(node: Node): boolean {
  return Boolean(ts.findAncestor(node, (outer) => (ts.isFunctionLike(outer) ? 'quit' : ts.isTryStatement(outer))));
}

// These values require no binding lookup, which can throw for an uninitialized or missing name.
function isInertValue(node: Node): boolean {
  const value = unwrapExpression(node);
  if (ts.isArrayLiteralExpression(value)) return value.elements.every(isInertValue);
  return (
    ts.isLiteralExpression(value) ||
    ts.isArrowFunction(value) ||
    ts.isFunctionExpression(value) ||
    ts.isOmittedExpression(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  );
}

// An inert value, or the built-in `Promise.resolve` or `reject` of one.
function surelyEvaluates(operand: Node, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(operand);
  if (!ts.isCallExpression(value)) return isInertValue(value);
  if (!isPromiseConstructorCall(value, new Set(['reject', 'resolve']), checker)) return false;
  return value.arguments.every(isInertValue);
}

// `allSettled` waits for everything it lists even when one rejects, so only an operand that throws before the call is
// made can leave while `value` is still suspended. Any operand not known to evaluate may be that one.
// This assumes standard promise machinery: a listed promise whose `constructor` lookup throws rejects the whole call
// early, and a listed value before the invocation is not checked for that.
function waitsForListed(aggregation: CallExpression, value: Node, checker: CheckerAdapter): boolean {
  const callee = unwrapExpression(aggregation.expression);
  const list = value.parent;
  if (!isAccess(callee) || staticMemberName(callee) !== 'allSettled' || !ts.isArrayLiteralExpression(list))
    return false;
  const later = list.elements.slice(list.elements.findIndex((element) => element === value) + 1);
  return [...later, ...aggregation.arguments.slice(1)].every((operand) => surelyEvaluates(operand, checker));
}

// Where the caller has finished waiting for an invoked function, as in `await (async () => {})()` or
// `await Promise.all([(async () => {})()])`. A list can reject while the function is still suspended, so inside a `try`
// it counts only when it waits for everything. Outside one, a rejection leaves the caller before anything written after
// the `await` runs.
function endOfAwait(callback: Node, checker: CheckerAdapter): number | undefined {
  const invocation = immediateInvocation(callback);
  if (!invocation) return;
  const value = outermostWrapper(invocation);
  const aggregation = aggregationListing(value, checker);
  const waiting = aggregation ? outermostWrapper(aggregation).parent : value.parent;
  if (!ts.isAwaitExpression(waiting)) return;
  if (aggregation && isInTry(waiting) && !waitsForListed(aggregation, value, checker)) return;
  return waiting.end;
}

// The assignments a file makes to the binding `name` refers to.
function writesOf(name: Identifier, checker: CheckerAdapter): Identifier[] {
  const symbol = checker.getSymbolAtLocation(name);
  const named = assignedIdentifiers(name.getSourceFile()).get(name.text) ?? [];
  return named.filter((target) => writtenSymbol(target, checker) === symbol);
}

// Whether `target` is written in a callback chained after `step`, which cannot run before `step` has.
function isWrittenFurtherAlong(target: Node, step: Node): boolean {
  return Boolean(
    ts.findAncestor(target, (node) => {
      const chained = callReceivingCallback(node)?.expression;
      return chained !== undefined && chained.pos <= step.pos && step.end <= chained.end;
    }),
  );
}

// A later write in this reaction or its directly awaited successor cannot rebind the alias before this read.
function isReboundOnlyFurtherAlong(name: Identifier, checker: CheckerAdapter): boolean {
  const declaration = checker.getSymbolAtLocation(name)?.declarations?.[0];
  const declaringFunction = declaration && ts.findAncestor(declaration, ts.isFunctionLike);
  const reaction = ts.findAncestor(name, ts.isFunctionLike);
  const step = reaction && promiseStepOf(reaction, checker);
  if (!declaringFunction || !step || ts.findAncestor(step, ts.isFunctionLike) !== declaringFunction) return false;
  return writesOf(name, checker).every((target) => {
    const owner = ts.findAncestor(target, ts.isFunctionLike);
    if (owner === declaringFunction) return true;
    if (owner === reaction)
      return (
        name.end <= target.pos &&
        !sharesLoop(name, target) &&
        !sharesLoop(step, target) &&
        finishesBeforeCallerContinues(reaction, checker)
      );
    const later = owner && promiseStepOf(owner, checker);
    if (!later || sharesLoop(step, target) || !ts.isAwaitExpression(outermostWrapper(later).parent)) return false;
    const callee = unwrapExpression(later.expression);
    return isAccess(callee) && unwrapExpression(callee.expression) === step;
  });
}

// A promise reaction never runs where it is registered. Even when the caller waits for it, whatever else that wait
// evaluates runs first, such as `(items = [], other)` listed beside it. Writes in the reaction itself are left to the
// walk, which reads them in order.
function isReboundBeforeReaction(node: Node, name: Identifier, checker: CheckerAdapter): boolean {
  const reaction = ts.findAncestor(node, (outer) => promiseStepOf(outer, checker) !== undefined);
  const step = reaction && promiseStepOf(reaction, checker);
  if (!reaction || !step) return false;
  const wait = ts.findAncestor(step, (outer) => ts.isAwaitExpression(outer) || ts.isStatement(outer));
  if (!wait) return false;
  return writesOf(name, checker).some(
    (target) =>
      wait.pos <= target.pos &&
      target.end <= wait.end &&
      !(reaction.pos <= target.pos && target.end <= reaction.end) &&
      !isWrittenFurtherAlong(target, step),
  );
}

// A direct, synchronous reset in the same statement list can replace the state before the setter reads it.
function isReboundByLocalReset(
  call: CallExpression,
  binding: Node,
  writes: Identifier[],
  checker: CheckerAdapter,
): boolean {
  const [target, ...others] = writes;
  if (!target || others.length > 0) return false;
  const assignment = target.parent;
  if (
    !ts.isBinaryExpression(assignment) ||
    assignment.left !== target ||
    assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken
  )
    return false;
  const value = unwrapExpression(assignment.right);
  if (!ts.isArrayLiteralExpression(value) && !ts.isObjectLiteralExpression(value)) return false;
  const statement = outermostWrapper(assignment).parent;
  if (!ts.isExpressionStatement(statement) || !ts.isBlock(statement.parent) || statement.parent.statements.length !== 1)
    return false;
  const reset = statement.parent.parent;
  if (!ts.isFunctionDeclaration(reset) || !reset.name || reset.asteriskToken) return false;
  // Even an async reset runs synchronously up to its first await, which may be inside the assigned literal.
  if (isAsyncFunction(reset)) {
    let suspended = false;
    walkNodes(
      value,
      (node) => {
        suspended = ts.isAwaitExpression(node);
        return suspended;
      },
      ts.isFunctionLike,
    );
    if (suspended) return false;
  }
  if (!isStableBinding(reset.name, checker)) return false;
  const setter = outermostWrapper(call).parent;
  if (!ts.isExpressionStatement(setter) || !ts.isBlock(setter.parent)) return false;
  const initialization = ts.findAncestor(binding, ts.isVariableDeclaration);
  // A hoisted var can be reset before its declaration runs and installs the original state.
  const initializesBeforeSetter =
    initialization?.initializer &&
    !(initialization.parent.flags & ts.NodeFlags.BlockScoped) &&
    initialization.end <= setter.pos &&
    ts.findAncestor(initialization, ts.isFunctionLike) === ts.findAncestor(setter, ts.isFunctionLike);
  return directCallsOf(reset, checker).some((invocation) => {
    const invoking = outermostWrapper(invocation).parent;
    return (
      ts.isExpressionStatement(invoking) &&
      invoking.parent === setter.parent &&
      invoking.end <= setter.pos &&
      (!initializesBeforeSetter || initialization.end <= invoking.pos)
    );
  });
}

// A callback that runs later, or an `async` invocation that has suspended, reads whatever the state binding holds by
// then. Unless every write is finished before the function starts, comes after the setter in the same run, or comes
// after the caller has awaited the function, that may not be the value that was changed.
function mayBeReboundBeforeRunning(call: CallExpression, state: Identifier, checker: CheckerAdapter): boolean {
  const symbol = checker.getSymbolAtLocation(state);
  const declaration = symbol?.declarations?.[0];
  if (!declaration) return false;
  const writes = writesOf(state, checker);
  if (writes.length === 0) return false;
  if (isReboundByLocalReset(call, declaration, writes, checker)) return true;
  if (isReboundBeforeReaction(call, state, checker)) return true;
  const deferred = ts.findAncestor(call, (node) => {
    // Callbacks around the declaration, such as a component passed to `memo`, do not capture it.
    if (node.pos <= declaration.pos && declaration.end <= node.end) return 'quit';
    if (isCallbackArgument(node)) return !finishesBeforeCallerContinues(node, checker);
    return isAsync(node) && immediateInvocation(node) !== undefined && followsSuspension(call, node);
  });
  if (!deferred) return false;
  const registering = ts.findAncestor(deferred.parent, ts.isFunctionLike);
  const finished = endOfAwait(deferred, checker) ?? Infinity;
  return writes.some(
    (target) =>
      !isWrittenAfter(call, target) &&
      ((target.end > deferred.pos && target.pos < finished) ||
        ts.findAncestor(target, ts.isFunctionLike) !== registering ||
        sharesLoop(target, deferred)),
  );
}

function stateSetterCalledBy(call: CallExpression, checker: CheckerAdapter): StateSetter | undefined {
  const callee = withoutParentheses(call.expression);
  if (!ts.isIdentifier(callee)) return;
  const symbol = checker.getSymbolAtLocation(callee);
  // The symbol's declaration is the binding element; the useState call hangs off the declaration two levels up.
  const declaration = symbol?.declarations?.[0]?.parent?.parent;
  const setter = declaration && stateSetterOf(declaration, checker);
  if (!declaration || !setter || setter.setterSymbol !== symbol) return;
  return keepsSetter(declaration, call, callee, checker) ? setter : undefined;
}

export {
  assignedIdentifiers,
  isLoopStatement,
  isReboundBeforeReaction,
  isReboundOnlyFurtherAlong,
  isStableBinding,
  mayBeReboundBeforeRunning,
  mayThrow,
  stateSetterCalledBy,
  writtenSymbol,
};
