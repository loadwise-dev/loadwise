// Signal and reactive-property values mutated in place: Solid `items().push(x)`, Angular `this.items().push(x)` and
// Lit `this.items.push(x)` on a `@state`/`@property` field. Each framework compares the old and new value by
// reference, so the change is never rendered unless a fresh value is written or an update is requested.
import { ts, isDefaultLibrary } from '../shared/analysis/compiler.js';
import { modulePathOf } from '../performance/analysis/call-syntax.js';
import { importedFrom } from '../security/bindings.js';
import { isReassigned } from '../security/taint/guards.js';
import { enclosingFunction, isAsyncFunction } from '../shared/analysis/ast-helpers.js';
import { staticMemberName } from '../shared/analysis/ast-semantics.js';
import {
  angularFactory,
  angularSignalCall,
  declarationOf,
  getterCallee,
  initializerCall,
  keepsDefaultEquality,
  mutatingMethods,
  solidSignalBinding,
} from './signal-sources.js';
import { isBeforeRender } from './signal-mutation-lifecycle.js';
import {
  isIncrementOrDecrement,
  isSignalUpdater,
  resolveCallable,
  resolveUpdater,
  sameValueUpdater,
  synchronousCallables,
} from './signal-callables.js';
import { unwrapStableAlias } from './signal-aliases.js';
import {
  createNotificationState,
  immediatelyInvokedCall,
  isAnalyzableCallable,
  isGeneratorCallable,
  shortCircuitOperators,
  updaterNotifies,
  withSameValueUpdater,
} from './signal-updater-flow.js';
import { findingAt, isAssignmentOperator } from './source-helpers.js';
import type { Mutation, MutationRule, ReactiveTarget } from './signal-mutation-lifecycle.js';
import type { CallableBody, NotificationState } from './signal-updater-flow.js';
import type {
  CallExpression,
  Decorator,
  ElementAccessExpression,
  Expression,
  IterationStatement,
  Node,
  PropertyAccessExpression,
  SourceFile,
  Statement,
  SwitchStatement,
} from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';

type ValuePathStep = PropertyAccessExpression | ElementAccessExpression;

const litDecoratorModule =
  /^(?:lit|lit-element|@lit\/reactive-element)(?:\/decorators(?:\.js|\/(?:state|property)\.js)?)?$/;
const litReactiveDecorators = new Set(['state', 'property']);
const collectionTypeNames = new Set(['Map', 'Set', 'WeakMap', 'WeakSet']);

const messages: Record<MutationRule, string> = {
  'angular-signal-mutated-in-place':
    'mutates the value held by an Angular signal in place, and the signal compares values by reference, so nothing that reads it is notified. Write a new value with `.set()` or `.update(items => [...items, item])`.',
  'lit-state-mutated-in-place':
    'mutates a Lit reactive property in place, and Lit compares the old and new value by reference, so the element does not re-render. Assign a new value (`this.items = [...this.items, item]`) or call `this.requestUpdate()`.',
  'solid-signal-mutated-in-place':
    'mutates the value held by a Solid signal in place, and the signal compares values by reference, so nothing that reads it updates. Set a new value (`setItems([...items(), item])`), or use a store.',
};

function mutationOf(node: Node): Mutation | undefined {
  if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
    const callee = node.expression;
    const method = callee.name.text;
    return mutatingMethods.has(method) ? { site: node, receiver: callee.expression, method } : undefined;
  }
  let target: Expression | undefined;
  if (ts.isBinaryExpression(node) && isAssignmentOperator(node.operatorToken.kind)) target = node.left;
  else if (ts.isDeleteExpression(node)) target = node.expression;
  else if (isIncrementOrDecrement(node)) target = node.operand;
  const access = target && ts.skipOuterExpressions(target);
  if (access && (ts.isPropertyAccessExpression(access) || ts.isElementAccessExpression(access)))
    return { site: node, receiver: access.expression };
}

// Signals created with options may set `equals: false` (Solid) or a custom `equal` (Angular).
function solidTarget(receiver: Expression, checker: CheckerAdapter): ReactiveTarget | undefined {
  const callee = getterCallee(receiver);
  const binding =
    callee && ts.isIdentifier(callee) ? solidSignalBinding(declarationOf(callee, checker), checker) : undefined;
  if (binding?.index !== 0 || !keepsDefaultEquality(binding.call, 'equals', checker)) return;
  return {
    ruleId: 'solid-signal-mutated-in-place',
    base: receiver,
    declaration: binding.pattern.elements[0],
    setter: binding.pattern.elements[1],
    initial: binding.call.arguments[0],
  };
}

function angularTarget(receiver: Expression, checker: CheckerAdapter): ReactiveTarget | undefined {
  const call = angularSignalCall(receiver, checker);
  const callee = getterCallee(receiver);
  const declaration = callee && declarationOf(callee, checker);
  if (
    !call ||
    !declaration ||
    angularFactory(call, checker) !== 'signal' ||
    !keepsDefaultEquality(call, 'equal', checker)
  )
    return;
  return { ruleId: 'angular-signal-mutated-in-place', base: receiver, declaration, initial: call.arguments[0] };
}

function isLitReactiveDecorator(decorator: Decorator, checker: CheckerAdapter): boolean {
  const expression = ts.skipOuterExpressions(decorator.expression);
  if (!ts.isCallExpression(expression)) return false;
  const binding = importedFrom(ts.skipOuterExpressions(expression.expression), checker);
  if (!binding?.exported || !litDecoratorModule.test(binding.module) || !litReactiveDecorators.has(binding.exported))
    return false;
  // A custom `hasChanged` may compare contents instead of references.
  return keepsDefaultEquality(expression, 'hasChanged', checker, 0);
}

function litTarget(receiver: Expression, checker: CheckerAdapter): ReactiveTarget | undefined {
  const field = ts.skipOuterExpressions(receiver);
  if (!ts.isPropertyAccessExpression(field) || field.expression.kind !== ts.SyntaxKind.ThisKeyword) return;
  const declaration = declarationOf(field.name, checker);
  if (!declaration || !ts.isPropertyDeclaration(declaration)) return;
  const decorators = ts.canHaveDecorators(declaration) ? ts.getDecorators(declaration) : undefined;
  if (!decorators?.some((decorator) => isLitReactiveDecorator(decorator, checker))) return;
  return { ruleId: 'lit-state-mutated-in-place', base: receiver, declaration, initial: declaration.initializer };
}

// The type says array, Map or Set: undefined when the type is unknown.
function isCollectionType(receiver: Expression, checker: CheckerAdapter): boolean | undefined {
  const type = checker.getTypeAtLocation(receiver);
  if (type.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown)) return;
  const name = type.getSymbol()?.name;
  return (
    checker.isArrayType(type) || checker.isTupleType?.(type) || (name !== undefined && collectionTypeNames.has(name))
  );
}

// The type says array, Map or Set; without a type, the starting value does: `[]`, `new Map()`.
function holdsCollection(receiver: Expression, target: ReactiveTarget, checker: CheckerAdapter): boolean {
  const typed = isCollectionType(receiver, checker);
  if (typed !== undefined) return typed;
  // The starting value says nothing about a value nested inside it.
  const initial = receiver === target.base && target.initial && ts.skipOuterExpressions(target.initial);
  if (!initial) return false;
  if (ts.isArrayLiteralExpression(initial)) return true;
  return (
    ts.isNewExpression(initial) &&
    ts.isIdentifier(initial.expression) &&
    collectionTypeNames.has(initial.expression.text)
  );
}

// A step below a signal value or field counts only while it is plain data: an array, Map, Set or a type the project
// declares, not a DOM node or library object such as `this.anchor.style`.
function isPlainData(value: Expression, checker: CheckerAdapter): boolean {
  if (isCollectionType(value, checker)) return true;
  const type = checker.getTypeAtLocation(value);
  if (type.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown)) return false;
  const declarations = type.getSymbol()?.declarations ?? [];
  return declarations.length > 0 && declarations.every((declaration) => !declaration.getSourceFile().isDeclarationFile);
}

function valuePath(
  receiver: Expression,
  matches: (base: Expression) => boolean,
): { base: Expression; steps: ValuePathStep[] } | undefined {
  const steps: ValuePathStep[] = [];
  for (let base = ts.skipOuterExpressions(receiver); ;) {
    if (matches(base)) return { base, steps };
    if (!ts.isPropertyAccessExpression(base) && !ts.isElementAccessExpression(base)) return;
    steps.push(base);
    base = ts.skipOuterExpressions(base.expression);
  }
}

// A getter can return a detached copy even when its declared type is ordinary data.
function isStoredPlainStep(step: ValuePathStep, checker: CheckerAdapter): boolean {
  if (!isPlainData(step, checker)) return false;
  const name = staticMemberName(step);
  const property = ts.isPropertyAccessExpression(step)
    ? checker.getSymbolAtLocation(step.name)
    : name !== undefined
      ? checker.getPropertyOfType(checker.getTypeAtLocation(step.expression), name)
      : undefined;
  return !property?.declarations?.some(ts.isGetAccessorDeclaration);
}

function isPlainValuePath(path: NonNullable<ReturnType<typeof valuePath>>, checker: CheckerAdapter): boolean {
  return (
    path.steps.length === 0 ||
    (isPlainData(path.base, checker) && path.steps.every((step) => isStoredPlainStep(step, checker)))
  );
}

// The receiver itself, or the signal value or Lit field it is nested in: `items()[0].tags`, `this.user.profile`.
function reactiveTarget(receiver: Expression, checker: CheckerAdapter): ReactiveTarget | undefined {
  let target: ReactiveTarget | undefined;
  const path = valuePath(receiver, (base) => {
    target = solidTarget(base, checker) ?? angularTarget(base, checker) ?? litTarget(base, checker);
    return target !== undefined;
  });
  return path && isPlainValuePath(path, checker) ? target : undefined;
}

function isCallOf(node: Node, declaration: Node, checker: CheckerAdapter): boolean {
  const callee = getterCallee(node);
  return Boolean(callee && declarationOf(callee, checker) === declaration);
}

// The member a call or access names on `this` or a plain identifier, resolved to its declaration.
function declarationNamed(expression: Expression, checker: CheckerAdapter): Node | undefined {
  const target = ts.skipOuterExpressions(expression);
  if (ts.isIdentifier(target)) return declarationOf(target, checker);
  if (ts.isPropertyAccessExpression(target) && target.expression.kind === ts.SyntaxKind.ThisKeyword)
    return declarationOf(target.name, checker);
}

function isPairedAccessor(argument: Expression, target: ReactiveTarget, checker: CheckerAdapter): boolean {
  // A reassignment after this setter call does not change what the call already received.
  const accessor = unwrapStableAlias(argument, checker, argument.pos);
  const symbol = ts.isIdentifier(accessor) ? checker.getSymbolAtLocation(accessor) : undefined;
  return (
    symbol?.valueDeclaration === target.declaration &&
    !isReassigned(accessor.getSourceFile(), symbol, checker, false, accessor.pos)
  );
}

function isUpdaterParameterArgument(argument: Expression, state: NotificationState, checker: CheckerAdapter): boolean {
  const unwrapped = unwrapStableAlias(argument, checker);
  if (!ts.isIdentifier(unwrapped)) return false;
  const declaration = declarationOf(unwrapped, checker);
  if (declaration === undefined || !state.sameValueParameters.has(declaration)) return false;
  // A parameter the helper reassigned before this call no longer holds the stored reference.
  const symbol = checker.getSymbolAtLocation(unwrapped);
  return !symbol || !isReassigned(declaration.getSourceFile(), symbol, checker, false, argument.pos);
}

// Whether the updater executes a read of `this` while the setter calls it. A method handed straight to the setter
// loses its receiver, so an executed read throws before the body can hand the setter a new value; a read captured by a
// closure nothing calls never runs, and a nested non-arrow function reads its own `this`.
function readsThis(node: Node, running: ReadonlySet<Node>): boolean {
  if (node.kind === ts.SyntaxKind.ThisKeyword) return true;
  let found = false;
  ts.forEachChild(node, (child) => {
    if (found) return;
    if (ts.isFunctionLike(child)) {
      if (ts.isArrowFunction(child) && running.has(child)) found = readsThis(child, running);
      return;
    }
    found = readsThis(child, running);
  });
  return found;
}

// A write after the mutation that hands the framework a new value, or asks it to render anyway. Reassigning the same
// reference (`this.items = this.items`) passes Lit's identity check and renders nothing.
function notifies(node: Node, target: ReactiveTarget, checker: CheckerAdapter, state?: NotificationState): boolean {
  if (target.ruleId === 'lit-state-mutated-in-place') {
    if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken)
      return (
        declarationNamed(node.left, checker) === target.declaration &&
        declarationNamed(node.right, checker) !== target.declaration
      );
    return (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      node.expression.expression.kind === ts.SyntaxKind.ThisKeyword &&
      node.expression.name.text === 'requestUpdate'
    );
  }
  if (!ts.isCallExpression(node)) return false;
  const argument = node.arguments[0];
  if (!argument || isCallOf(argument, target.declaration, checker)) return false;
  // A stable local that holds the getter's value is the stored reference, exactly like a direct getter call.
  if (isCallOf(unwrapStableAlias(argument, checker), target.declaration, checker)) return false;
  if (state && isUpdaterParameterArgument(argument, state, checker)) return false;
  const updater = resolveUpdater(argument, checker);
  // A method handed straight to the setter loses its receiver, so an executed read of `this` throws before it can hand
  // the setter a new value. A read captured by a closure the method never calls does not run, so it cannot throw here.
  if (
    updater &&
    ts.isMethodDeclaration(updater) &&
    updater.body &&
    readsThis(updater.body, synchronousCallables(updater.body, checker))
  )
    return false;
  const keepsValue = () => {
    if (!updater || sameValueUpdater(updater, checker) === undefined) return false;
    const nestedState = withSameValueUpdater(state, updater);
    // Suppressing the current mutation needs a proven notification; an unknown helper is not proof.
    return (
      !updater.body ||
      updaterNotifies({ updater, target, checker, state: nestedState, notifies, resolveCallable, isKnownSafeCall }) !==
        'notified'
    );
  };
  if (target.setter)
    return (
      declarationNamed(node.expression, checker) === target.setter &&
      !isPairedAccessor(argument, target, checker) &&
      !keepsValue()
    );
  const callee = ts.skipOuterExpressions(node.expression);
  if (!ts.isPropertyAccessExpression(callee) || declarationNamed(callee.expression, checker) !== target.declaration)
    return false;
  return callee.name.text === 'set' || (callee.name.text === 'update' && !keepsValue());
}

// A `return` or `throw` statement between the mutation and the node, in a block the node is in, means the node never
// runs after the mutation.
function isUnreachableAfter(node: Node, owner: Node, position: number): boolean {
  for (let child = node, parent = node.parent; parent && child !== owner; child = parent, parent = parent.parent) {
    if (!ts.isBlock(parent)) continue;
    const exits = parent.statements.some(
      (statement) =>
        statement.pos >= position &&
        statement.end <= child.pos &&
        (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)),
    );
    if (exits) return true;
  }
  return false;
}

// For a hoisted helper consisting of one notification, the invocation orders the write relative to the mutation.
function hoistedNotificationFollows(notification: Node, mutation: Node, owner: Node, checker: CheckerAdapter): boolean {
  const helper = enclosingFunction(notification);
  if (!helper || !ts.isFunctionDeclaration(helper) || !helper.name || !helper.body || helper.asteriskToken)
    return false;
  if (isAsyncFunction(helper) || enclosingFunction(helper) !== owner) return false;
  const block = helper.parent;
  if (!ts.isBlock(block) || !ts.isExpressionStatement(mutation.parent) || mutation.parent.parent !== block)
    return false;
  const statement = notification.parent;
  if (
    (!ts.isExpressionStatement(statement) && !ts.isReturnStatement(statement)) ||
    statement.expression !== notification ||
    helper.body.statements.length !== 1 ||
    helper.body.statements[0] !== statement
  )
    return false;

  const symbol = checker.getSymbolAtLocation(helper.name);
  if (!symbol || isReassigned(block, symbol, checker)) return false;
  return block.statements.some((candidate) => {
    if (!ts.isExpressionStatement(candidate) || candidate.pos < mutation.end) return false;
    const call = ts.skipOuterExpressions(candidate.expression);
    return (
      ts.isCallExpression(call) &&
      call.arguments.length === 0 &&
      ts.isIdentifier(call.expression) &&
      checker.getSymbolAtLocation(call.expression) === symbol &&
      !isUnreachableAfter(call, owner, mutation.end)
    );
  });
}

function inOppositeBranch(mutation: Node, site: Node, owner: Node): boolean {
  for (let child = mutation; child !== owner; child = child.parent) {
    const parent = child.parent;
    if (!ts.isIfStatement(parent) && !ts.isConditionalExpression(parent)) continue;
    const first = ts.isIfStatement(parent) ? parent.thenStatement : parent.whenTrue;
    const second = ts.isIfStatement(parent) ? parent.elseStatement : parent.whenFalse;
    if (child === first && second && second.pos <= site.pos && site.end <= second.end) return true;
  }
  return false;
}

function isReported(mutation: Mutation, target: ReactiveTarget, checker: CheckerAdapter): boolean {
  if (mutation.method && !holdsCollection(mutation.receiver, target, checker)) return false;
  const owner = enclosingFunction(mutation.site);
  if (!owner || isBeforeRender(owner, target, mutation)) return false;
  let notified = false;
  const followsMutation = (site: Node) =>
    site.pos >= mutation.site.end &&
    !inOppositeBranch(mutation.site, site, owner) &&
    !isUnreachableAfter(site, owner, mutation.site.end);
  const visit = (node: Node): void => {
    if (notified) return;
    if (node !== owner && isSignalUpdater(node)) {
      const invoked = immediatelyInvokedCall(node);
      if (invoked && !isGeneratorCallable(node)) {
        // A write inside an immediately invoked function protects the mutation only when it runs on every path of
        // that function, and only when the call itself comes after the mutation.
        notified =
          followsMutation(invoked) &&
          updaterNotifies({
            updater: node,
            target,
            checker,
            state: createNotificationState(),
            notifies,
            resolveCallable,
            isKnownSafeCall,
          }) === 'notified';
        return;
      }
    }
    if (node !== owner && ts.isFunctionLike(node) && !ts.isFunctionDeclaration(node)) return;
    if (notifies(node, target, checker)) {
      notified =
        (enclosingFunction(node) === owner && followsMutation(node)) ||
        hoistedNotificationFollows(node, mutation.site, owner, checker);
    }
    if (!notified) ts.forEachChild(node, visit);
  };
  visit(owner);
  return !notified;
}

// --- updaters that change the previous value and hand it back ---

// The writable signal an updater call writes: a Solid setter `setItems(updater)` or Angular `items.update(updater)`.
function updaterTarget(call: CallExpression, checker: CheckerAdapter): ReactiveTarget | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  const setter = ts.isIdentifier(callee) ? solidSignalBinding(declarationOf(callee, checker), checker) : undefined;
  if (setter) {
    if (setter.index !== 1 || !keepsDefaultEquality(setter.call, 'equals', checker)) return;
    return {
      ruleId: 'solid-signal-mutated-in-place',
      base: callee,
      declaration: setter.pattern.elements[0],
      setter: setter.pattern.elements[1],
    };
  }
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'update') return;
  const declaration = declarationNamed(callee.expression, checker);
  const signalCall = initializerCall(declaration);
  if (!declaration || !signalCall || angularFactory(signalCall, checker) !== 'signal') return;
  if (!keepsDefaultEquality(signalCall, 'equal', checker)) return;
  return { ruleId: 'angular-signal-mutated-in-place', base: callee.expression, declaration };
}

function hasUnsafeCallbackArg(
  call: CallExpression,
  target: ReactiveTarget,
  checker: CheckerAdapter,
  state: NotificationState,
): boolean {
  for (const arg of call.arguments) {
    const cb = resolveCallable(arg, checker);
    if (!cb) {
      if (ts.isFunctionLike(ts.skipOuterExpressions(arg))) return true;
      continue;
    }
    if (!isAnalyzableCallable(cb) || !cb.body) return true;
    const status = updaterNotifies({
      updater: cb,
      target,
      checker,
      state,
      notifies,
      resolveCallable,
      isKnownSafeCall,
    });
    if (status !== 'quiet') return true;
  }
  return false;
}

function isKnownSafeCall(
  call: CallExpression,
  target: ReactiveTarget,
  updater: CallableBody,
  checker: CheckerAdapter,
  state: NotificationState,
): boolean {
  if (isCallOf(call, target.declaration, checker)) return true;
  const callee = ts.skipOuterExpressions(call.expression);
  if (target.setter && declarationNamed(callee, checker) === target.setter) return true;
  if (
    ts.isPropertyAccessExpression(callee) &&
    declarationNamed(callee.expression, checker) === target.declaration &&
    (callee.name.text === 'set' || callee.name.text === 'update')
  ) {
    return true;
  }
  const symbol = ts.isIdentifier(callee)
    ? checker.getSymbolAtLocation(callee)
    : ts.isPropertyAccessExpression(callee)
      ? checker.getSymbolAtLocation(callee.name)
      : undefined;
  // A dependency's declaration file describes an API that cannot reach the project's signals, but a declaration file
  // the project ships only carries the types of JavaScript it also wrote, which can call the setter itself.
  const declared = symbol?.valueDeclaration;
  if (
    declared?.getSourceFile().isDeclarationFile &&
    (isDefaultLibrary(checker, declared.getSourceFile()) || modulePathOf(declared) !== undefined)
  ) {
    return !hasUnsafeCallbackArg(call, target, checker, state);
  }
  if (ts.isPropertyAccessExpression(callee) && mutatingMethods.has(callee.name.text)) {
    return (
      valuePath(
        callee.expression,
        (base) => ts.isIdentifier(base) && updater.parameters.some((param) => declarationOf(base, checker) === param),
      ) !== undefined
    );
  }
  return false;
}

// `setItems((items) => { items.push(item); return items; })`: the updater hands back the same reference, so the
// signal sees no change.
function updaterMutations(
  call: CallExpression,
  checker: CheckerAdapter,
): { site: Node; rule: MutationRule; receiver: Expression }[] {
  if (call.arguments.length !== 1) return [];
  const argument = ts.skipOuterExpressions(call.arguments[0]);
  const updater = resolveUpdater(argument, checker);
  if (!updater?.body) return [];
  const body = updater.body;
  const parameter = sameValueUpdater(updater, checker);
  if (!parameter) return [];
  const target = updaterTarget(call, checker);
  const owner = enclosingFunction(call);
  // Lifecycle and later writes apply at the setter call site, outside the updater body.
  if (!target || !owner || isUnreachableAfter(call, owner, owner.pos)) return [];
  if (!isReported({ site: call, receiver: target.base }, target, checker)) return [];
  const signal = target;
  const updaterCallable = updater;
  const state = createNotificationState(updater);
  const found: { site: Node; rule: MutationRule; receiver: Expression }[] = [];

  function reportMutation(mutation: Mutation): void {
    if (isUnreachableAfter(mutation.site, updaterCallable, body.pos)) return;
    const notifications = updaterNotifies(
      {
        updater: updaterCallable,
        target: signal,
        checker,
        state: { ...state, seen: new Set() },
        notifies,
        resolveCallable,
        isKnownSafeCall,
      },
      mutation.site,
    );
    if (notifications !== 'quiet') return;
    const path = valuePath(
      mutation.receiver,
      (base) => ts.isIdentifier(base) && declarationOf(base, checker) === parameter,
    );
    if (path && isPlainValuePath(path, checker) && (!mutation.method || isCollectionType(mutation.receiver, checker)))
      found.push({
        site: ts.isIdentifier(argument) || ts.isPropertyAccessExpression(argument) ? call : mutation.site,
        rule: signal.ruleId,
        receiver: mutation.receiver,
      });
  }

  // `rewrote` is true once every path through the visited code has replaced the stored value, so a later in-place
  // change is invisible to readers. A write inside one branch does not make the following statement rewritten.
  function visitStatements(statements: readonly Statement[], rewrote: boolean): boolean {
    let next = rewrote;
    for (const statement of statements) {
      if (next) return true;
      next = visit(statement, next);
    }
    return next;
  }

  // A `for` initializer and a loop condition run on every path through the loop; a body may be skipped. A `do` body
  // runs at least once, but a jump inside it can leave before a later write.
  function leavesEarly(node: Node): boolean {
    let found = false;
    const inspect = (child: Node): void => {
      if (found) return;
      if (
        ts.isBreakStatement(child) ||
        ts.isContinueStatement(child) ||
        ts.isReturnStatement(child) ||
        ts.isThrowStatement(child)
      ) {
        found = true;
        return;
      }
      if (ts.isFunctionLike(child) || ts.isIterationStatement(child, false) || ts.isSwitchStatement(child)) return;
      ts.forEachChild(child, inspect);
    };
    ts.forEachChild(node, inspect);
    return found;
  }

  function visitLoop(node: IterationStatement | SwitchStatement, rewrote: boolean): boolean {
    if (ts.isDoStatement(node)) {
      const body = visit(node.statement, rewrote);
      const condition = visit(node.expression, rewrote);
      // The condition exits only after the body ran, so both completes are definite unless a jump leaves early.
      return leavesEarly(node.statement) ? rewrote : body || condition;
    }
    let next = rewrote;
    ts.forEachChild(node, (child) => {
      const definite = ts.isSwitchStatement(node)
        ? child === node.expression
        : child !== node.statement && !(ts.isForStatement(node) && child === node.incrementor);
      const after = visit(child, next);
      if (definite) next = after;
    });
    return next;
  }

  function visitStructure(node: Node, rewrote: boolean): boolean {
    if (ts.isBlock(node) || ts.isSourceFile(node)) return visitStatements(node.statements, rewrote);
    if (ts.isIfStatement(node)) {
      if (visit(node.expression, rewrote)) return true;
      const thenRewrote = visit(node.thenStatement, rewrote);
      return node.elseStatement ? thenRewrote && visit(node.elseStatement, rewrote) : rewrote;
    }
    if (ts.isConditionalExpression(node)) {
      if (visit(node.condition, rewrote)) return true;
      return visit(node.whenTrue, rewrote) && visit(node.whenFalse, rewrote);
    }
    if (ts.isBinaryExpression(node) && shortCircuitOperators.has(node.operatorToken.kind)) {
      if (visit(node.left, rewrote)) return true;
      // The right operand runs only when the left one is not short-circuited.
      visit(node.right, rewrote);
      return rewrote;
    }
    if (ts.isIterationStatement(node, false) || ts.isSwitchStatement(node)) return visitLoop(node, rewrote);
    let next = rewrote;
    ts.forEachChild(node, (child) => {
      next = visit(child, next);
    });
    return next;
  }

  function visit(node: Node, rewrote: boolean): boolean {
    if (rewrote || ts.isFunctionLike(node)) return rewrote;
    const mutation = mutationOf(node);
    if (mutation) reportMutation(mutation);
    // The node's own write happens after its operands are evaluated.
    const after = visitStructure(node, rewrote);
    return notifies(node, signal, checker, state) || after;
  }

  visit(body, false);
  return found;
}

// A Lit field counts only through a decorator imported from a Lit module, so a bare `lit` (`split`, `literal`) is not
// a marker; the import specifier is.
const frameworkMarkers = /solid-js|@angular\/core|['"](?:lit|lit-element|@lit\/[\w-]+)(?:\/[\w./-]*)?['"]/;

function checkSignalMutations(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  if (!frameworkMarkers.test(sourceFile.text)) return [];
  const findings: Finding[] = [];
  const report = (site: Node, receiver: Expression, ruleId: MutationRule) =>
    findings.push(findingAt(sourceFile, file, site, ruleId, `\`${receiver.getText(sourceFile)}\` ${messages[ruleId]}`));
  const visit = (node: Node): void => {
    const mutation = mutationOf(node);
    const target = mutation && reactiveTarget(mutation.receiver, checker);
    if (mutation && target && isReported(mutation, target, checker))
      report(mutation.site, mutation.receiver, target.ruleId);
    if (ts.isCallExpression(node))
      for (const found of updaterMutations(node, checker)) report(found.site, found.receiver, found.rule);
    ts.forEachChild(node, visit);
  };
  visit(sourceFile);
  return findings;
}

export { checkSignalMutations };
