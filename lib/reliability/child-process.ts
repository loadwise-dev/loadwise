// A child process whose spawn fails (missing binary, no permission, out of memory) emits 'error' on the next tick.
// With no listener the parent process crashes, so every spawned process needs one or must be handed to code that
// has one.
import { hasBitFlag } from '../shared/analysis/ast-helpers.js';
import { ts } from '../shared/analysis/compiler.js';
import { walkNodes } from './walk.js';
import { findingAt, isIgnoredSource } from './source-helpers.js';
import { outermostWrapper, referencesTo } from './resource-leaks.js';
import {
  isUnshadowedGlobal,
  resolveImportedBinding,
  staticMemberName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { moduleName } from '../security/bindings.js';
import { isReassigned } from '../security/taint/guards.js';
import type { CallExpression, Expression, Node, SourceFile, VariableDeclaration } from 'typescript';
import type { CheckerAdapter, Finding, ModuleBinding, SymbolAdapter } from '../shared/types.js';

// exec and execFile report a failed spawn through their callback, so only the callback-free form is a risk.
const alwaysEmitting = new Set(['spawn', 'fork']);
const callbackAccepting = new Set(['exec', 'execFile']);
// cross-spawn's `spawn` returns the ChildProcess of child_process.spawn; its sync variants return results.
const spawningModules = new Set(['child_process', 'cross-spawn']);
const listenerMethods = new Set(['on', 'once', 'addListener', 'prependListener', 'prependOnceListener']);
// Array methods that run their callback before returning.
const synchronousIterators = new Set([
  'every',
  'filter',
  'find',
  'findIndex',
  'flatMap',
  'forEach',
  'map',
  'reduce',
  'some',
]);
// How many local helper calls deep a listener registration is followed.
const maxHelperDepth = 4;

type RequireBindingEvidence = {
  binding: ModuleBinding;
  firstWrite: number | undefined;
  topLevelInitializationEnd: number | undefined;
};
export type RequireBindings = Map<SymbolAdapter, RequireBindingEvidence | undefined>;

function isNodeRequire(expression: Expression, checker: CheckerAdapter): boolean {
  if (isUnshadowedGlobal(expression, 'require', checker)) return true;
  if (!ts.isIdentifier(expression)) return false;
  const declaration = checker.getSymbolAtLocation(expression)?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !ts.isVariableDeclarationList(declaration.parent) ||
    !(declaration.parent.flags & ts.NodeFlags.Const)
  )
    return false;
  const initializer = unwrapExpression(declaration.initializer);
  if (!initializer || !ts.isCallExpression(initializer)) return false;
  const factory = resolveImportedBinding(unwrapExpression(initializer.expression), checker);
  return factory?.module === 'module' && factory.exported === 'createRequire';
}

// A global CommonJS require or an immutable require created by Node.
function requiredModule(node: Node, checker: CheckerAdapter): ModuleBinding | undefined {
  if (!ts.isCallExpression(node) || node.arguments.length !== 1) return;
  const [specifier] = node.arguments;
  if (!isNodeRequire(unwrapExpression(node.expression), checker) || !ts.isStringLiteralLike(specifier)) return;
  return { module: moduleName(specifier.text), exported: '*' };
}

function requiredDeclaration(declaration: Node, checker: CheckerAdapter): ModuleBinding | undefined {
  if (ts.isVariableDeclaration(declaration)) {
    const initializer = unwrapExpression(declaration.initializer);
    return initializer && requiredModule(initializer, checker);
  }
  if (!ts.isBindingElement(declaration) || declaration.dotDotDotToken || !ts.isObjectBindingPattern(declaration.parent))
    return;
  const variable = declaration.parent.parent;
  if (!ts.isVariableDeclaration(variable)) return;
  const initializer = unwrapExpression(variable.initializer);
  const member = declaration.propertyName ?? declaration.name;
  const owner = initializer && requiredModule(initializer, checker);
  return owner && ts.isIdentifier(member) ? { module: owner.module, exported: member.text } : undefined;
}

function firstBindingWrite(sourceFile: SourceFile, symbol: SymbolAdapter, checker: CheckerAdapter): number | undefined {
  let firstWrite: number | undefined;
  for (const statement of sourceFile.statements) {
    if (!isReassigned(statement, symbol, checker)) continue;
    // Only a top-level expression proves the write cannot run before that statement starts.
    if (!ts.isExpressionStatement(statement)) return Number.NEGATIVE_INFINITY;
    firstWrite ??= statement.pos;
  }
  return firstWrite;
}

function topLevelInitializationEnd(declaration: Node): number | undefined {
  if (!ts.isVariableDeclaration(declaration)) return;
  const statement = declaration.parent.parent;
  if (ts.isVariableStatement(statement) && ts.isSourceFile(statement.parent)) return declaration.end;
}

// A var can have uninitialized redeclarations. A second initializer gives it an unknown value.
function requireBindingEvidence(
  expression: Expression,
  checker: CheckerAdapter,
  bindings: RequireBindings,
): RequireBindingEvidence | undefined {
  const symbol = checker.getSymbolAtLocation(expression);
  if (!symbol) return;
  if (bindings.has(symbol)) return bindings.get(symbol);
  const declarations = symbol.declarations?.filter((node) => !ts.isVariableDeclaration(node) || node.initializer);
  const declaration = declarations?.length === 1 ? declarations[0] : undefined;
  const binding = declaration && requiredDeclaration(declaration, checker);
  const evidence =
    declaration && binding && spawningModules.has(binding.module)
      ? {
          binding,
          firstWrite: firstBindingWrite(expression.getSourceFile(), symbol, checker),
          topLevelInitializationEnd: topLevelInitializationEnd(declaration),
        }
      : undefined;
  bindings.set(symbol, evidence);
  return evidence;
}

function requiredBindingAt(
  evidence: RequireBindingEvidence | undefined,
  topLevelPosition: number | undefined,
): ModuleBinding | undefined {
  if (!evidence) return;
  const { binding, firstWrite, topLevelInitializationEnd } = evidence;
  if (
    firstWrite === undefined ||
    (topLevelPosition !== undefined &&
      topLevelInitializationEnd !== undefined &&
      topLevelPosition >= topLevelInitializationEnd &&
      topLevelPosition < firstWrite)
  )
    return binding;
}

// The module export a callee stands for: `spawn`, `run` (an alias), `cp.spawn`, `cp['spawn']` or
// `require('child_process').spawn`. The default export of `child_process` is the module object.
function moduleExport(
  expression: Expression,
  checker: CheckerAdapter,
  bindings: RequireBindings,
  topLevelPosition?: number,
): ModuleBinding | undefined {
  const node = unwrapExpression(expression);
  if (ts.isIdentifier(node)) {
    const imported = resolveImportedBinding(node, checker);
    const binding = imported ?? requiredBindingAt(requireBindingEvidence(node, checker, bindings), topLevelPosition);
    return binding?.exported === 'default' ? { module: binding.module, exported: '*' } : binding;
  }
  if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) {
    const owner = moduleExport(node.expression, checker, bindings, topLevelPosition);
    const member = staticMemberName(node);
    return owner?.exported === '*' && member !== undefined ? { module: owner.module, exported: member } : undefined;
  }
  return requiredModule(node, checker);
}

function memberWriteOwner(
  expression: Expression,
  checker: CheckerAdapter,
  bindings: RequireBindings,
  topLevelPosition: number,
): ModuleBinding | undefined {
  const owner = moduleExport(expression, checker, bindings, topLevelPosition);
  if (owner) return owner;
  const alias = unwrapExpression(expression);
  if (!ts.isIdentifier(alias)) return;
  const declaration = checker.getSymbolAtLocation(alias)?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !ts.isVariableDeclarationList(declaration.parent) ||
    !(declaration.parent.flags & ts.NodeFlags.Const)
  )
    return;
  const initializer = unwrapExpression(declaration.initializer);
  const statement = declaration.parent.parent;
  if (!initializer || !ts.isIdentifier(initializer) || !ts.isVariableStatement(statement)) return;
  const source = checker.getSymbolAtLocation(initializer)?.valueDeclaration;
  // A direct alias captures the namespace value at initialization, before any provably later rebind.
  if (!source || !ts.isVariableDeclaration(source) || !source.initializer) return;
  const sourceStatement = source.parent.parent;
  if (
    ts.isVariableStatement(sourceStatement) &&
    ts.isSourceFile(statement.parent) &&
    sourceStatement.parent === statement.parent &&
    sourceStatement.pos < statement.pos
  ) {
    const evidence = requireBindingEvidence(initializer, checker, bindings);
    if (evidence && (evidence.firstWrite === undefined || statement.pos < evidence.firstWrite)) return evidence.binding;
  }
}

// The module member a call runs, as `module:member`, so a replaced member of one module leaves the other alone.
function replacementKey(module: string, member: string): string {
  return `${module}:${member}`;
}

// The member a call spawns with and the replacement that would stand in for it.
function spawnedMember(
  call: CallExpression,
  checker: CheckerAdapter,
  bindings: RequireBindings,
): { member: string; replacement: string } | undefined {
  const origin = moduleExport(call.expression, checker, bindings, isTopLevelCall(call) ? call.pos : undefined);
  if (!origin?.exported) return;
  // cross-spawn 7 is itself `spawn` (a default import or the required module) and also has `.spawn`.
  if (origin.module === 'cross-spawn')
    return origin.exported === '*' || origin.exported === 'spawn'
      ? { member: 'spawn', replacement: replacementKey(origin.module, origin.exported) }
      : undefined;
  if (origin.module !== 'child_process') return;
  const member = childProcessMember(call, origin.exported, checker);
  return member === undefined ? undefined : { member, replacement: replacementKey(origin.module, member) };
}

// A value whose type can be called, or whose type is unknown, may be the callback; an argument array or options
// object cannot.
function mayBeCallback(value: Expression, checker: CheckerAdapter): boolean {
  const type = checker.getTypeAtLocation(value);
  if (hasBitFlag(type.flags, ts.TypeFlags.Any) || hasBitFlag(type.flags, ts.TypeFlags.Unknown)) return true;
  const members = type.isUnion() ? (type.types ?? []) : [type];
  return members.length > 0 && members.every((member) => member.getCallSignatures().length > 0);
}

function childProcessMember(call: CallExpression, member: string, checker: CheckerAdapter): string | undefined {
  if (alwaysEmitting.has(member)) return member;
  // The first argument is the command or file, never the callback; a later identifier or member (`handlers.done`) may be the callback.
  const hasCallback = call.arguments.some((argument, index) => {
    const value = unwrapExpression(argument);
    return (
      ts.isFunctionLike(value) ||
      (index > 0 &&
        (ts.isIdentifier(value) || ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value)) &&
        mayBeCallback(value, checker))
    );
  });
  return callbackAccepting.has(member) && !hasCallback ? member : undefined;
}

// `child.on('error', ...)`, or any listener call whose event name is not a literal, which could be this one.
function registersErrorListener(call: CallExpression): boolean {
  const eventName = unwrapExpression(call.arguments.at(0));
  if (!eventName) return false;
  return !ts.isStringLiteralLike(eventName) || eventName.text === 'error';
}

// `child.on`, `child['on']` or `child[key]` with `node` as the receiver; undefined otherwise.
function memberAccessOn(node: Node): Expression | undefined {
  const access = node.parent;
  if ((ts.isPropertyAccessExpression(access) || ts.isElementAccessExpression(access)) && access.expression === node)
    return access;
}

// `(() => { ... })()`, also through parentheses, `as` or `!`.
function isImmediatelyInvoked(fn: Node): boolean {
  const callee = outermostWrapper(fn);
  return ts.isCallExpression(callee.parent) && callee.parent.expression === callee;
}

// `handlers.forEach(run)`, `Array.from(handlers, run)` or `new Promise(run)`: `run` is called before the call returns.
function runsDuringCall(argument: Node, checker: CheckerAdapter): boolean {
  const call = argument.parent;
  if (ts.isNewExpression(call))
    return (
      call.arguments?.[0] === argument && isUnshadowedGlobal(unwrapExpression(call.expression), 'Promise', checker)
    );
  if (!ts.isCallExpression(call)) return false;
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  const method = staticMemberName(callee) ?? '';
  if (method === 'from' && isUnshadowedGlobal(unwrapExpression(callee.expression), 'Array', checker))
    return call.arguments[1] === argument;
  return call.arguments[0] === argument && synchronousIterators.has(method);
}

// The method a function is: `{ attach() {} }`, `{ attach: () => {} }` or a class field holding a function.
function methodMember(fn: Node): Node | undefined {
  if (ts.isMethodDeclaration(fn)) return fn;
  const parent = outermostWrapper(fn).parent;
  if (ts.isPropertyAssignment(parent) || ts.isPropertyDeclaration(parent)) return parent;
}

function methodName(member: Node): string | undefined {
  if (!ts.isMethodDeclaration(member) && !ts.isPropertyAssignment(member) && !ts.isPropertyDeclaration(member)) return;
  return ts.isIdentifier(member.name) || ts.isStringLiteralLike(member.name) ? member.name.text : undefined;
}

// What a call names when it calls this function: `function attach() {}`, `const attach = () => {}`, a method, or
// the class of a constructor.
function helperDeclaration(fn: Node): Node | undefined {
  // `const Watcher = class {}` is constructed through its variable.
  if (ts.isConstructorDeclaration(fn)) return ts.isClassDeclaration(fn.parent) ? fn.parent : ownerBinding(fn.parent);
  const member = methodMember(fn);
  if (member) return member;
  if (ts.isFunctionDeclaration(fn)) return fn.name ? fn : undefined;
  if (!ts.isFunctionExpression(fn) && !ts.isArrowFunction(fn)) return;
  const initializer = outermostWrapper(fn);
  const parent = initializer.parent;
  return ts.isVariableDeclaration(parent) && ts.isIdentifier(parent.name) && parent.initializer === initializer
    ? parent
    : undefined;
}

function isDeclaredBy(node: Node, declaration: Node, checker: CheckerAdapter): boolean {
  return Boolean(checker.getSymbolAtLocation(node)?.declarations?.includes(declaration));
}

// The declaration naming a method's object or class: `class Watcher` or `const watcher = { ... }`.
function ownerBinding(owner: Node): Node | undefined {
  if (ts.isClassDeclaration(owner)) return owner;
  const parent = outermostWrapper(owner).parent;
  if (ts.isVariableDeclaration(parent)) return parent;
}

// `watcher.attach()` calls the method when `attach` resolves to it. The name alone is trusted only on the owner
// itself, through `this` inside it or through its binding, so an unrelated `server.start()` is not taken for it.
function callsMethod(callee: Node, member: Node, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  if (staticMemberName(callee) !== methodName(member)) return false;
  if (ts.isPropertyAccessExpression(callee) && isDeclaredBy(callee.name, member, checker)) return true;
  const receiver = unwrapExpression(callee.expression);
  const owner = member.parent;
  if (receiver.kind === ts.SyntaxKind.ThisKeyword) return callee.pos >= owner.pos && callee.end <= owner.end;
  const binding = ownerBinding(owner);
  return binding !== undefined && isDeclaredBy(receiver, binding, checker);
}

// The calls that run a helper: those naming it, constructions included, and those that are handed it and call it
// before returning.
function callsRunning(declaration: Node, scope: Node, checker: CheckerAdapter): Node[] {
  const calls: Node[] = [];
  // An overloaded function has several declarations; the implementation is not the symbol's value declaration.
  const namesHelper = (node: Node): boolean => ts.isIdentifier(node) && isDeclaredBy(node, declaration, checker);
  const isMethod = methodName(declaration) !== undefined;
  walkNodes(scope, (node) => {
    const callee =
      ts.isCallExpression(node) || ts.isNewExpression(node) ? unwrapExpression(node.expression) : undefined;
    if (callee && (isMethod ? callsMethod(callee, declaration, checker) : namesHelper(callee))) calls.push(node);
    else if (ts.isIdentifier(node)) {
      const argument = outermostWrapper(node);
      if (runsDuringCall(argument, checker) && namesHelper(node)) calls.push(argument.parent);
    }
  });
  return calls;
}

// The function that declares a helper, or `scope` when no function sits between them.
function declaringScopeOf(declaration: Node, scope: Node): Node {
  let current = declaration.parent;
  while (current !== scope && !ts.isFunctionLike(current)) current = current.parent;
  return current;
}

// The latest position in `scope` from which a local helper runs, if it is called in time at all. A `const` helper
// exists only after its declaration: a call written before it counts only when its declaring scope runs that call
// afterwards, however early that scope is itself called.
// `trail` holds the helpers already being traced: meeting one again is recursion, which adds no way in from outside.
function helperRunPosition(fn: Node, scope: Node, checker: CheckerAdapter, trail: Set<Node>): number | undefined {
  const declaration = helperDeclaration(fn);
  if (!declaration || trail.has(declaration)) return;
  // Giving up on a deep chain proves nothing, so count it as in time rather than report a listener as missing.
  if (trail.size >= maxHelperDepth) return Number.POSITIVE_INFINITY;
  const deeper = new Set(trail).add(declaration);
  const declaringScope = declaringScopeOf(declaration, scope);
  let latest: number | undefined;
  for (const call of callsRunning(declaration, scope, checker)) {
    const position = runPosition(call, scope, checker, deeper);
    if (position === undefined) continue;
    // Function declarations are hoisted, and a method exists as soon as its object does.
    const declared =
      ts.isFunctionDeclaration(declaration) ||
      methodName(declaration) !== undefined ||
      call.pos >= declaration.end ||
      (runPosition(call, declaringScope, checker, deeper) ?? 0) >= declaration.end;
    if (declared) latest = Math.max(position, latest ?? position);
  }
  return latest;
}

// Where in `scope` the node runs, when that is in the same tick: directly, in an immediately invoked function, an
// array iteration callback, an `Array.from` mapper, a Promise executor or a local helper that is run there. A
// callback handed to other code may run too late or never.
function runPosition(node: Node, scope: Node, checker: CheckerAdapter, trail = new Set<Node>()): number | undefined {
  for (let current = node.parent; current !== scope; current = current.parent) {
    if (!ts.isFunctionLike(current)) continue;
    if (isImmediatelyInvoked(current) || runsDuringCall(outermostWrapper(current), checker)) continue;
    return helperRunPosition(current, scope, checker, trail);
  }
  return node.pos;
}

// The ways a spawned process is used without being given an error listener or passed on. Any other use of the
// value (argument, return, property assignment, destructuring) hands it to code this rule cannot see.
type Use = 'plain' | 'listener' | 'escapes';

function useOf(reference: Node): Use {
  const node = outermostWrapper(reference);
  const access = memberAccessOn(node);
  if (!access) return 'escapes';
  const method = staticMemberName(access);
  if (method === undefined) return 'escapes';
  const call = outermostWrapper(access).parent;
  if (!listenerMethods.has(method)) return 'plain';
  if (!ts.isCallExpression(call) || call.expression !== outermostWrapper(access)) return 'plain';
  if (registersErrorListener(call)) return 'listener';
  // Listener methods return the emitter, so `child.on('close', f).on('error', g)` still registers one.
  const chained = outermostWrapper(call).parent;
  if (ts.isPropertyAccessExpression(chained) || ts.isElementAccessExpression(chained)) return useOf(call);
  // The chain's value is the process itself: passed to a call, returned or stored in an alias, it has been handed on.
  return ts.isCallExpression(chained) ||
    ts.isNewExpression(chained) ||
    ts.isReturnStatement(chained) ||
    ts.isVariableDeclaration(chained) ||
    ts.isBinaryExpression(chained)
    ? 'escapes'
    : 'plain';
}

function declarationLacksErrorListener(declaration: VariableDeclaration, checker: CheckerAdapter): boolean {
  const statement = declaration.parent.parent;
  if (!ts.isVariableStatement(statement) || !ts.isIdentifier(declaration.name)) return false;
  const scope = statement.parent;
  return referencesTo(declaration, scope, checker).every((reference) => {
    const use = useOf(reference);
    return use === 'plain' || (use === 'listener' && runPosition(reference, scope, checker) === undefined);
  });
}

// `spawn(...)` on its own, or `spawn(...).unref()`: nothing can have attached a listener.
function resultIsUnheld(call: CallExpression): boolean {
  const node = outermostWrapper(call);
  const parent = node.parent;
  if (ts.isExpressionStatement(parent) || (ts.isVoidExpression(parent) && ts.isExpressionStatement(parent.parent)))
    return true;
  const access = memberAccessOn(node);
  const method = access && staticMemberName(access);
  if (!access || method === undefined) return false;
  const outer = outermostWrapper(access).parent;
  if (!ts.isCallExpression(outer) || outer.expression !== outermostWrapper(access)) return false;
  if (listenerMethods.has(method)) return !registersErrorListener(outer) && resultIsUnheld(outer);
  return method === 'unref' && isStatement(outer);
}

function isStatement(call: CallExpression): boolean {
  return ts.isExpressionStatement(call.parent);
}

function lacksErrorListener(call: CallExpression, checker: CheckerAdapter): boolean {
  const parent = outermostWrapper(call).parent;
  if (ts.isVariableDeclaration(parent) && parent.initializer === outermostWrapper(call))
    return declarationLacksErrorListener(parent, checker);
  return resultIsUnheld(call);
}

// exec and execFile keep an internal 'error' listener, so a failed spawn goes unnoticed instead of crashing.
function failureMessage(member: string): string {
  if (callbackAccepting.has(member))
    return `Node handles ${member}() spawn errors internally. Here no callback or application error listener receives the failure, and a failed spawn can skip the 'exit' event. Pass a callback or add child.on('error', ...).`;
  return `This ${member}() child process has no 'error' listener. If the spawn fails (a missing binary, no permission), Node emits 'error' and, with no listener, the parent process crashes. Add child.on('error', ...) or wait with events.once(child, 'exit').`;
}

function isTopLevelCall(call: CallExpression): boolean {
  const expression = outermostWrapper(call);
  const parent = expression.parent;
  if (ts.isExpressionStatement(parent)) return ts.isSourceFile(parent.parent);
  if (ts.isVoidExpression(parent)) {
    const statement = outermostWrapper(parent).parent;
    return ts.isExpressionStatement(statement) && ts.isSourceFile(statement.parent);
  }
  if (!ts.isVariableDeclaration(parent) || parent.initializer !== expression) return false;
  const statement = parent.parent.parent;
  return ts.isVariableStatement(statement) && ts.isSourceFile(statement.parent);
}

function memberWritePosition(node: Node): number | undefined {
  const target = outermostWrapper(node);
  if (!ts.isAssignmentTarget(target)) return;
  const assignment = target.parent;
  if (!ts.isBinaryExpression(assignment) || assignment.left !== target) return Number.NEGATIVE_INFINITY;
  const operator = assignment.operatorToken.kind;
  // The original built-in method is truthy and non-nullish.
  if (operator === ts.SyntaxKind.BarBarEqualsToken || operator === ts.SyntaxKind.QuestionQuestionEqualsToken) return;
  const statement = outermostWrapper(assignment).parent;
  if (!ts.isExpressionStatement(statement)) return Number.NEGATIVE_INFINITY;
  if (ts.isSourceFile(statement.parent)) return assignment.pos;
  const branch = ts.isBlock(statement.parent) ? statement.parent : statement;
  const conditional = branch.parent;
  if (
    ts.isIfStatement(conditional) &&
    conditional.thenStatement === branch &&
    unwrapExpression(conditional.expression).kind === ts.SyntaxKind.FalseKeyword
  )
    return;
  return Number.NEGATIVE_INFINITY;
}

function receiverSymbol(expression: Expression, checker: CheckerAdapter): SymbolAdapter | undefined {
  const receiver = unwrapExpression(expression);
  if (ts.isIdentifier(receiver)) return checker.getSymbolAtLocation(receiver);
}

// Where a callee that is an alias read its method from the module object; named imports never read it there.
function aliasMemberRead(identifier: Expression, checker: CheckerAdapter): Node | undefined {
  const declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (!declaration) return;
  if (ts.isBindingElement(declaration)) return declaration;
  if (!ts.isVariableDeclaration(declaration)) return;
  const initializer = unwrapExpression(declaration.initializer);
  if (!initializer) return;
  return ts.isIdentifier(initializer) ? aliasMemberRead(initializer, checker) : declaration;
}

function topLevelReadPosition(read: Node): number | undefined {
  if (ts.isCallExpression(read)) return isTopLevelCall(read) ? read.pos : undefined;
  const declaration = ts.isBindingElement(read) ? read.parent.parent : read;
  const statement = declaration.parent.parent;
  if (ts.isVariableStatement(statement) && ts.isSourceFile(statement.parent)) return declaration.pos;
}

// Only a read that provably runs before every replacement still holds the built-in method.
function mayReadReplacement(read: Node, firstWrite: number): boolean {
  const position = topLevelReadPosition(read);
  return position === undefined || position >= firstWrite;
}

function checkChildProcesses(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  const text = sourceFile.text;
  if ((!text.includes('child_process') && !text.includes('cross-spawn')) || isIgnoredSource(sourceFile, file))
    return [];
  const requireBindings: RequireBindings = new Map();
  // Only direct top-level statements establish order. Other writes can affect any call.
  const firstMemberWrite = new Map<string, number>();
  const calls: { call: CallExpression; member: string; replacement: string }[] = [];
  walkNodes(sourceFile, (node: Node) => {
    if (ts.isCallExpression(node)) {
      const spawned = spawnedMember(node, checker, requireBindings);
      if (spawned) calls.push({ call: node, ...spawned });
      return;
    }
    if (!ts.isPropertyAccessExpression(node) && !ts.isElementAccessExpression(node)) return;
    const member = staticMemberName(node);
    if (!member || (!alwaysEmitting.has(member) && !callbackAccepting.has(member))) return;
    const position = memberWritePosition(node);
    if (position === undefined) return;
    const owner = memberWriteOwner(node.expression, checker, requireBindings, position);
    if (owner && spawningModules.has(owner.module) && owner.exported === '*') {
      const key = replacementKey(owner.module, member);
      firstMemberWrite.set(key, Math.min(firstMemberWrite.get(key) ?? position, position));
    } else if (position === Number.NEGATIVE_INFINITY) {
      // Different require bindings can share the namespace object before either is rebound.
      const symbol = receiverSymbol(node.expression, checker);
      const binding = symbol && requireBindings.get(symbol)?.binding;
      if (binding?.exported === '*') firstMemberWrite.set(replacementKey(binding.module, member), position);
    }
  });
  const findings: Finding[] = [];
  for (const { call, member, replacement } of calls) {
    const callee = unwrapExpression(call.expression);
    const read = ts.isIdentifier(callee) ? aliasMemberRead(callee, checker) : call;
    const firstWrite = firstMemberWrite.get(replacement);
    if (read && firstWrite !== undefined && mayReadReplacement(read, firstWrite)) continue;
    if (!lacksErrorListener(call, checker)) continue;
    findings.push(findingAt(sourceFile, file, call, 'child-process-without-error-listener', failureMessage(member)));
  }
  return findings;
}

export { checkChildProcesses, moduleExport };
