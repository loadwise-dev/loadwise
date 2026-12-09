// Signal and reactive-property values mutated in place: Solid `items().push(x)`, Angular `this.items().push(x)` and
// Lit `this.items.push(x)` on a `@state`/`@property` field. Each framework compares the old and new value by
// reference, so the change is never rendered unless a fresh value is written or an update is requested.
import { ts } from '../performance/engine/compiler.js';
import { walkSkippingFunctions } from '../performance/frontend/frontend-helpers.js';
import { importedFrom } from '../security/bindings.js';
import { isReassigned } from '../security/taint/guards.js';
import { enclosingFunction, isAsyncFunction, isConstDeclaration } from '../shared/analysis/ast-helpers.js';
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
import { findingAt, isAssignmentOperator } from './source-helpers.js';
import type {
  ArrowFunction,
  CallExpression,
  ConciseBody,
  Decorator,
  ElementAccessExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  MethodDeclaration,
  Node,
  PostfixUnaryExpression,
  PropertyAccessExpression,
  PrefixUnaryExpression,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';

type MutationRule = 'angular-signal-mutated-in-place' | 'lit-state-mutated-in-place' | 'solid-signal-mutated-in-place';
type SignalUpdater = ArrowFunction | FunctionExpression | FunctionDeclaration;
type CallableBody = SignalUpdater | MethodDeclaration;
type NotificationStatus = 'notified' | 'quiet' | 'unknown';
type ValuePathStep = PropertyAccessExpression | ElementAccessExpression;

interface Mutation {
  site: Node;
  receiver: Expression;
  // Set for a method call such as `push` or `add`, which only mutates when the value is a collection.
  method?: string;
}

interface ReactiveTarget {
  ruleId: MutationRule;
  // The signal getter call or Lit field the mutation reaches through, possibly below it: `items()[0].tags`.
  base: Expression;
  // The declaration behind the signal or field, which a later write to it is matched against.
  declaration: Node;
  // The declaration of the paired Solid setter.
  setter?: Node;
  // The value the signal or field starts with.
  initial?: Expression;
}

const litDecoratorModule =
  /^(?:lit|lit-element|@lit\/reactive-element)(?:\/decorators(?:\.js|\/(?:state|property)\.js)?)?$/;
const litReactiveDecorators = new Set(['state', 'property']);
const collectionTypeNames = new Set(['Map', 'Set', 'WeakMap', 'WeakSet']);
const deferredCallNames = new Set([
  'setTimeout',
  'setInterval',
  'setImmediate',
  'nextTick',
  'queueMicrotask',
  'requestAnimationFrame',
  'requestIdleCallback',
  'then',
  'catch',
  'finally',
]);
// Methods that run before the next render applies, so a change made there is still rendered.
const beforeRenderMethods: Record<MutationRule, ReadonlySet<string>> = {
  'angular-signal-mutated-in-place': new Set(['constructor', 'ngOnChanges', 'ngOnInit']),
  'lit-state-mutated-in-place': new Set(['constructor', 'willUpdate', 'update']),
  'solid-signal-mutated-in-place': new Set(),
};

const messages: Record<MutationRule, string> = {
  'angular-signal-mutated-in-place':
    'mutates the value held by an Angular signal in place, and the signal compares values by reference, so nothing that reads it is notified. Write a new value with `.set()` or `.update(items => [...items, item])`.',
  'lit-state-mutated-in-place':
    'mutates a Lit reactive property in place, and Lit compares the old and new value by reference, so the element does not re-render. Assign a new value (`this.items = [...this.items, item]`) or call `this.requestUpdate()`.',
  'solid-signal-mutated-in-place':
    'mutates the value held by a Solid signal in place, and the signal compares values by reference, so nothing that reads it updates. Set a new value (`setItems([...items(), item])`), or use a store.',
};

function isIncrementOrDecrement(node: Node): node is PrefixUnaryExpression | PostfixUnaryExpression {
  if (!ts.isPrefixUnaryExpression(node) && !ts.isPostfixUnaryExpression(node)) return false;
  return node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken;
}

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
  const options = expression.arguments[0];
  const hasCustomCheck =
    options &&
    ts.isObjectLiteralExpression(options) &&
    options.properties.some((property) => property.name?.getText() === 'hasChanged');
  return !hasCustomCheck;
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
  return checker.isArrayType(type) || (name !== undefined && collectionTypeNames.has(name));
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
  if (checker.isTupleType?.(type)) return true;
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

function unwrapStableAlias(expression: Expression, checker: CheckerAdapter): Expression {
  const sourceFile = expression.getSourceFile();
  const seen = new Set<Node>();
  let current = ts.skipOuterExpressions(expression);
  while (ts.isIdentifier(current)) {
    const symbol = checker.getSymbolAtLocation(current);
    const declaration = symbol?.valueDeclaration;
    if (!declaration || declaration.getSourceFile() !== sourceFile || seen.has(declaration)) break;
    seen.add(declaration);
    if (
      ts.isVariableDeclaration(declaration) &&
      declaration.initializer &&
      (isConstDeclaration(declaration) || (symbol && !isReassigned(sourceFile, symbol, checker)))
    ) {
      current = ts.skipOuterExpressions(declaration.initializer);
      continue;
    }
    break;
  }
  return current;
}

function isPairedAccessor(argument: Expression, target: ReactiveTarget, checker: CheckerAdapter): boolean {
  const accessor = unwrapStableAlias(argument, checker);
  const symbol = ts.isIdentifier(accessor) ? checker.getSymbolAtLocation(accessor) : undefined;
  return symbol?.valueDeclaration === target.declaration && !isReassigned(accessor.getSourceFile(), symbol, checker);
}

// A write after the mutation that hands the framework a new value, or asks it to render anyway. Reassigning the same
// reference (`this.items = this.items`) passes Lit's identity check and renders nothing.
function notifies(
  node: Node,
  target: ReactiveTarget,
  checker: CheckerAdapter,
  seenUpdaters: Set<Node> = new Set(),
): boolean {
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
  const keepsValue = () => {
    const updater = resolveUpdater(argument, checker);
    if (!updater || sameValueUpdater(updater, checker) === undefined) return false;
    return !updater.body || updaterNotifies(updater, target, checker, updater.body.pos, seenUpdaters) === 'quiet';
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

function isSuperUpdate(node: Node): boolean {
  if (!ts.isCallExpression(node)) return false;
  const callee = ts.skipOuterExpressions(node.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    callee.expression.kind === ts.SyntaxKind.SuperKeyword &&
    callee.name.text === 'update'
  );
}

function superUpdateCanReach(call: Node, site: Node, owner: Node): boolean {
  let exclusiveBranch = false;
  let sharedLoop = false;
  let crossesFinally = false;
  let catchesThrow = false;
  let exits: Node | undefined;
  for (let child = call, parent = call.parent; parent && child !== owner; child = parent, parent = parent.parent) {
    if (ts.isIfStatement(parent) && child === parent.thenStatement && parent.elseStatement) {
      exclusiveBranch ||= site.pos >= parent.elseStatement.pos && site.end <= parent.elseStatement.end;
    }
    if (ts.isIterationStatement(parent, false)) sharedLoop ||= site.pos >= parent.pos && site.end <= parent.end;
    if (ts.isTryStatement(parent)) {
      crossesFinally ||= parent.finallyBlock !== undefined;
      catchesThrow ||= child === parent.tryBlock && parent.catchClause !== undefined;
    }
    if (ts.isBlock(parent) && ts.isExpressionStatement(child) && child.expression === call && parent.end <= site.pos) {
      exits = parent.statements[parent.statements.indexOf(child) + 1];
    }
  }
  const terminates = exits && (ts.isReturnStatement(exits) || (ts.isThrowStatement(exits) && !catchesThrow));
  // Different iterations can take different branches, and a finally block still runs on abrupt completion.
  return (!exclusiveBranch || sharedLoop) && (!terminates || crossesFinally);
}

// Lit renders inside `super.update()`, so a change made after it in `update()` waits for an update nothing requests.
function followsSuperUpdate(owner: Node, mutation: Mutation): boolean {
  let found = false;
  walkSkippingFunctions(owner, (node) => {
    if (!found && node.end <= mutation.site.pos && isSuperUpdate(node))
      found = superUpdateCanReach(node, mutation.site, owner);
  });
  return found;
}

function isBeforeRender(owner: Node, target: ReactiveTarget, mutation: Mutation): boolean {
  const name = ts.isConstructorDeclaration(owner)
    ? 'constructor'
    : ts.isMethodDeclaration(owner) && owner.name.getText();
  if (name === 'update' && target.ruleId === 'lit-state-mutated-in-place' && followsSuperUpdate(owner, mutation))
    return false;
  if (name && beforeRenderMethods[target.ruleId].has(name)) return true;
  // Solid: code in the function that creates the signal runs once, before the first render reads it.
  return target.setter !== undefined && enclosingFunction(target.declaration) === owner;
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

function isReported(mutation: Mutation, target: ReactiveTarget, checker: CheckerAdapter): boolean {
  if (mutation.method && !holdsCollection(mutation.receiver, target, checker)) return false;
  const owner = enclosingFunction(mutation.site);
  if (!owner || isBeforeRender(owner, target, mutation)) return false;
  let notified = false;
  const visit = (node: Node): void => {
    if (notified) return;
    if (notifies(node, target, checker)) {
      notified =
        (node.pos >= mutation.site.end && !isUnreachableAfter(node, owner, mutation.site.end)) ||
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

// A concise body is the parameter itself, or every `return` hands it back and the block ends with one.
function returnsParameter(body: ConciseBody, parameter: Node, checker: CheckerAdapter): boolean {
  const isParameter = (value: Expression) => {
    const name = ts.skipOuterExpressions(value);
    return ts.isIdentifier(name) && declarationOf(name, checker) === parameter;
  };
  if (!ts.isBlock(body)) return isParameter(body);
  const last = body.statements.at(-1);
  if (!last || !ts.isReturnStatement(last)) return false;
  let same = true;
  const visit = (node: Node): void => {
    if (ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node)) {
      same &&= node.expression !== undefined && isParameter(node.expression);
    }
    ts.forEachChild(node, visit);
  };
  ts.forEachChild(body, visit);
  return same;
}

function isSignalUpdater(node: Node): node is SignalUpdater {
  return ts.isArrowFunction(node) || ts.isFunctionExpression(node) || ts.isFunctionDeclaration(node);
}

function isDeferredCall(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  const name = ts.isIdentifier(callee) ? callee : ts.isPropertyAccessExpression(callee) ? callee.name : undefined;
  if (!name || !deferredCallNames.has(name.text)) return false;
  const declaration = checker.getSymbolAtLocation(name)?.valueDeclaration;
  return !declaration || declaration.getSourceFile().isDeclarationFile;
}

function isKnownSafeCall(
  call: CallExpression,
  target: ReactiveTarget,
  updater: CallableBody,
  checker: CheckerAdapter,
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
  if (symbol?.valueDeclaration?.getSourceFile().isDeclarationFile) return true;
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

function resolveCallable(expression: Expression, checker: CheckerAdapter): CallableBody | undefined {
  const value = unwrapStableAlias(expression, checker);
  if (isSignalUpdater(value)) return value.body ? value : undefined;
  if (ts.isIdentifier(value)) {
    const symbol = checker.getSymbolAtLocation(value);
    const declaration = symbol?.valueDeclaration;
    if (
      declaration?.getSourceFile() === value.getSourceFile() &&
      symbol &&
      ts.isFunctionDeclaration(declaration) &&
      declaration.body &&
      !isReassigned(value.getSourceFile(), symbol, checker)
    ) {
      return declaration;
    }
  }
  if (ts.isPropertyAccessExpression(value) && value.expression.kind === ts.SyntaxKind.ThisKeyword) {
    const declaration = declarationOf(value.name, checker);
    if (
      declaration?.getSourceFile() === value.getSourceFile() &&
      ts.isMethodDeclaration(declaration) &&
      declaration.body
    )
      return declaration;
  }
}

// Synchronous notifications on the updater's direct path protect readers from stale state; deferred callbacks do not.
function updaterNotifies(
  updater: CallableBody,
  target: ReactiveTarget,
  checker: CheckerAdapter,
  afterPos: number,
  seenUpdaters: Set<Node> = new Set(),
): NotificationStatus {
  if (!updater.body || seenUpdaters.has(updater)) return 'quiet';
  seenUpdaters.add(updater);
  let status: NotificationStatus = 'quiet';
  walkSkippingFunctions(updater.body, (node) => {
    if (status === 'notified') return;
    if (node.pos < afterPos || isUnreachableAfter(node, updater, afterPos)) return;
    if (notifies(node, target, checker, seenUpdaters)) {
      status = 'notified';
      return;
    }
    if (!ts.isCallExpression(node) || isDeferredCall(node, checker) || isKnownSafeCall(node, target, updater, checker))
      return;
    const helper = resolveCallable(node.expression, checker);
    if (!helper || !helper.body || isAsyncFunction(helper) || (!ts.isArrowFunction(helper) && helper.asteriskToken)) {
      status = 'unknown';
      return;
    }
    const nested = updaterNotifies(helper, target, checker, helper.body.pos, seenUpdaters);
    if (nested === 'notified') status = 'notified';
    else if (nested === 'unknown') status = 'unknown';
  });
  seenUpdaters.delete(updater);
  return status;
}

function resolveUpdater(argument: Expression, checker: CheckerAdapter): SignalUpdater | undefined {
  const callable = resolveCallable(argument, checker);
  return callable && isSignalUpdater(callable) ? callable : undefined;
}

function sameValueUpdater(updater: SignalUpdater | undefined, checker: CheckerAdapter) {
  if (!updater?.body || isAsyncFunction(updater) || (!ts.isArrowFunction(updater) && updater.asteriskToken)) return;
  if (updater.parameters.some((param) => param.initializer)) return;
  const parameter = updater.parameters[0];
  if (!parameter || !ts.isIdentifier(parameter.name) || parameter.dotDotDotToken) return;
  const symbol = checker.getSymbolAtLocation(parameter.name);
  if (symbol && returnsParameter(updater.body, parameter, checker) && !isReassigned(updater.body, symbol, checker))
    return parameter;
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
  const found: { site: Node; rule: MutationRule; receiver: Expression }[] = [];
  const visit = (node: Node): void => {
    if (ts.isFunctionLike(node)) return;
    const mutation = mutationOf(node);
    if (
      mutation &&
      !isUnreachableAfter(node, updater, body.pos) &&
      updaterNotifies(updater, target, checker, mutation.site.end) === 'quiet'
    ) {
      const path = valuePath(
        mutation.receiver,
        (base) => ts.isIdentifier(base) && declarationOf(base, checker) === parameter,
      );
      if (path && isPlainValuePath(path, checker) && (!mutation.method || isCollectionType(mutation.receiver, checker)))
        found.push({ site: ts.isIdentifier(argument) ? call : node, rule: target.ruleId, receiver: mutation.receiver });
    }
    ts.forEachChild(node, visit);
  };
  ts.forEachChild(body, visit);
  return found;
}

const frameworkMarkers = /solid-js|@angular\/core|lit/;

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
