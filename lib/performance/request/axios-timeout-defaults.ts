import { ts } from '../../shared/analysis/compiler.js';
import {
  constInitializer,
  effectiveProperty,
  forEachExecutedNode,
  isUnshadowedGlobal,
  resolveImportedBinding,
  staticFalsy,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type {
  BinaryExpression,
  Block,
  CallExpression,
  Expression,
  Identifier,
  Node,
  SourceFile,
  Statement,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, RuleContext } from '../../shared/types.js';

type AxiosTimeoutState = 'limited' | 'limited-or-nullish' | 'nullish' | 'falsy' | 'unknown';
type DefaultsIdentity = 'original' | 'replaced' | 'maybe';

interface AxiosDefaultsState {
  timeout: AxiosTimeoutState;
  identity: DefaultsIdentity;
}

interface AxiosNodeEffect extends AxiosDefaultsState {
  mutates: boolean;
  calls: boolean;
}

interface AxiosTimeoutScope {
  before: Map<Statement, AxiosDefaultsState>;
  initializerLimits: Map<VariableDeclaration, boolean>;
  endsLimited: boolean;
  // End of the last top-level statement that may call something without a limit, or -1.
  unlimitedCallEnd: number;
  identity: DefaultsIdentity;
}

const defaultTimeoutScopes = new WeakMap<Block | SourceFile, AxiosTimeoutScope>();
const conciseBodyMutations = new WeakMap<Expression, boolean>();
type AxiosCallMutation = 'none' | 'timeout' | 'defaults' | 'limited';
const localHelperMutations = new WeakMap<Block | Expression, AxiosCallMutation>();
const detachedHelperMutations = new WeakMap<Block | Expression, AxiosCallMutation>();
const reassignedBindings = new WeakMap<SourceFile, WeakSet<Node>>();
const defaultsBindings = new WeakMap<Node, DefaultsIdentity>();

// `import axios from 'axios'`, `const axios = require('axios')` or an alias of either, for projects
// whose axios types do not resolve.
function importsDefaultAxios(receiver: Identifier, checker: CheckerAdapter): boolean {
  const binding = resolveImportedBinding(receiver, checker);
  return binding?.module === 'axios' && (binding.exported === 'default' || binding.exported === '*');
}

function isDefaultAxios(receiver: Identifier, context: RuleContext): boolean {
  if (context.isPackageType(receiver, ['axios'], ['AxiosStatic'])) return true;
  const unresolved = context.checker.getTypeAtLocation(receiver).flags & ts.TypeFlags.Any;
  return !!unresolved && importsDefaultAxios(receiver, context.checker);
}

function isAxiosDefaultsMember(value: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(value) && !ts.isElementAccessExpression(value)) return false;
  const receiver = unwrapExpression(value.expression);
  return staticMemberName(value) === 'defaults' && ts.isIdentifier(receiver) && importsDefaultAxios(receiver, checker);
}

function isAxiosDefaults(value: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(value)) return isAxiosDefaultsMember(value, checker);
  const initializer = constInitializer(value, checker);
  if (initializer) return isAxiosDefaultsMember(initializer, checker);
  const binding = checker.getSymbolAtLocation(value)?.declarations?.[0];
  if (
    !binding ||
    !ts.isBindingElement(binding) ||
    binding.initializer ||
    binding.dotDotDotToken ||
    !ts.isIdentifier(binding.name) ||
    !ts.isObjectBindingPattern(binding.parent) ||
    staticPropertyName(binding.propertyName ?? binding.name) !== 'defaults'
  )
    return false;

  const declaration = binding.parent.parent;
  if (!ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const)) return false;
  const receiver = unwrapExpression(declaration.initializer);
  return !!receiver && ts.isIdentifier(receiver) && importsDefaultAxios(receiver, checker);
}

function isAxiosTimeoutMutationTarget(target: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(target);
  if (isAxiosDefaultsMember(value, checker)) return true;
  if (!ts.isPropertyAccessExpression(value) && !ts.isElementAccessExpression(value)) return false;
  const key = staticMemberName(value);
  return (key === 'timeout' || key === undefined) && isAxiosDefaults(unwrapExpression(value.expression), checker);
}

function axiosTimeoutValue(expression: Expression, checker: CheckerAdapter): AxiosTimeoutState {
  let value = unwrapExpression(expression);
  if (ts.isIdentifier(value)) {
    const initializer = constInitializer(value, checker);
    if (initializer?.getSourceFile() === value.getSourceFile() && initializer.end < value.pos) value = initializer;
  }
  if (
    value.kind === ts.SyntaxKind.NullKeyword ||
    ts.isVoidExpression(value) ||
    isUnshadowedGlobal(value, 'undefined', checker)
  )
    return 'nullish';
  if (staticFalsy(value, checker)) return 'falsy';
  if (ts.isNumericLiteral(value) && Number.isFinite(Number(value.text)) && Number(value.text) > 0) return 'limited';
  return 'unknown';
}

function objectAssignMutation(
  call: CallExpression,
  identity: DefaultsIdentity,
  checker: CheckerAdapter,
): AxiosCallMutation {
  const callee = unwrapExpression(call.expression);
  if (
    !(ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee)) ||
    staticMemberName(callee) !== 'assign' ||
    !isUnshadowedGlobal(unwrapExpression(callee.expression), 'Object', checker)
  )
    return 'none';

  const [target, ...sources] = call.arguments;
  if (!target || sources.length === 0) return 'none';
  const receiver = unwrapExpression(target);
  const replacesDefaults = ts.isIdentifier(receiver) && importsDefaultAxios(receiver, checker);
  if (
    !replacesDefaults &&
    (!isAxiosDefaults(receiver, checker) || timeoutTargetIdentity(receiver, identity, checker) === 'replaced')
  )
    return 'none';

  const key = replacesDefaults ? 'defaults' : 'timeout';
  const mayWrite = sources.some((source) => {
    const value = unwrapExpression(source);
    return !ts.isObjectLiteralExpression(value) || effectiveProperty(value, key) !== undefined;
  });
  if (!mayWrite) return 'none';
  if (replacesDefaults) return 'defaults';
  const source = sources.length === 1 ? unwrapExpression(sources[0]) : undefined;
  if (source && ts.isObjectLiteralExpression(source) && source.properties.length === 1) {
    const [property] = source.properties;
    if (
      ts.isPropertyAssignment(property) &&
      staticPropertyName(property.name) === 'timeout' &&
      axiosTimeoutValue(property.initializer, checker) === 'limited'
    )
      return 'limited';
  }
  return 'timeout';
}

function collectReassignedBindings(source: SourceFile, checker: CheckerAdapter): WeakSet<Node> {
  const bindings = new WeakSet<Node>();
  const pending: Node[] = [source];
  for (let node = pending.pop(); node; node = pending.pop()) {
    if (ts.isIdentifier(node) && ts.isAssignmentTarget(node)) {
      const symbol = ts.isShorthandPropertyAssignment(node.parent)
        ? checker.getShorthandAssignmentValueSymbol(node.parent)
        : checker.getSymbolAtLocation(node);
      for (const declaration of symbol?.declarations ?? []) bindings.add(declaration);
    }
    ts.forEachChild(node, (child) => {
      pending.push(child);
    });
  }
  return bindings;
}

function isReassigned(declaration: Node, checker: CheckerAdapter): boolean {
  const source = declaration.getSourceFile();
  const cached = reassignedBindings.get(source);
  if (cached) return cached.has(declaration);
  const bindings = collectReassignedBindings(source, checker);
  reassignedBindings.set(source, bindings);
  return bindings.has(declaration);
}

function resolveLocalHelper(call: CallExpression, checker: CheckerAdapter) {
  const callee = unwrapExpression(call.expression);
  if (!ts.isIdentifier(callee)) return;
  const declarations = checker.getSymbolAtLocation(callee)?.declarations;
  if (!declarations || declarations.length !== 1) return;
  const [declaration] = declarations;
  if (declaration.getSourceFile() !== call.getSourceFile()) return;

  const helper = ts.isFunctionDeclaration(declaration)
    ? declaration
    : ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const
      ? unwrapExpression(declaration.initializer)
      : undefined;
  if (
    !helper ||
    (!ts.isFunctionDeclaration(helper) && !ts.isFunctionExpression(helper) && !ts.isArrowFunction(helper)) ||
    !helper.body ||
    helper.asteriskToken
  )
    return;
  return { helper, body: helper.body };
}

// A helper that runs nothing cannot send a request or reach a handler during module load.
function isInertHelperCall(call: CallExpression, checker: CheckerAdapter): boolean {
  const resolved = resolveLocalHelper(call, checker);
  if (!resolved) return false;
  const { helper, body } = resolved;
  return (
    helper.parameters.length === 0 &&
    ts.isBlock(body) &&
    body.statements.every((statement) => {
      if (!ts.isExpressionStatement(statement)) return false;
      const expression = unwrapExpression(statement.expression);
      return ts.isCallExpression(expression) && isPrimitiveConsoleLog(expression, checker);
    }) &&
    (!ts.isFunctionDeclaration(helper) || !isReassigned(helper, checker))
  );
}

function localHelperMutation(
  call: CallExpression,
  identity: DefaultsIdentity,
  checker: CheckerAdapter,
): AxiosCallMutation {
  const resolved = resolveLocalHelper(call, checker);
  if (!resolved) return 'none';
  const { helper, body } = resolved;

  // After a replacement, writes through the public property no longer reach the live defaults.
  const detached = identity === 'replaced';
  const cache = detached ? detachedHelperMutations : localHelperMutations;
  const cached = cache.get(body);
  if (cached !== undefined) return cached;
  // Inspect one resolved helper body. Do not follow a chain of helper calls.
  const statement = ts.isBlock(body) && body.statements.length === 1 ? body.statements[0] : undefined;
  const write = statement && ts.isExpressionStatement(statement) ? unwrapExpression(statement.expression) : undefined;
  if (
    helper.parameters.length === 0 &&
    write &&
    ts.isBinaryExpression(write) &&
    write.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    ts.isPropertyAccessExpression(write.left) &&
    staticMemberName(write.left) === 'timeout' &&
    isAxiosDefaultsMember(unwrapExpression(write.left.expression), checker) &&
    axiosTimeoutValue(write.right, checker) === 'limited' &&
    (!ts.isFunctionDeclaration(helper) || !isReassigned(helper, checker))
  ) {
    cache.set(body, 'limited');
    return 'limited';
  }
  const start: AxiosDefaultsState = detached
    ? { timeout: 'limited', identity: 'replaced' }
    : { timeout: 'unknown', identity: 'original' };
  const result = axiosTimeoutAfterNode(body, start, checker, false);
  let mutation: AxiosCallMutation = 'none';
  if (result.identity !== start.identity) mutation = 'defaults';
  else if (detached ? result.timeout !== start.timeout : result.mutates) mutation = 'timeout';
  cache.set(body, mutation);
  return mutation;
}

function isPrimitiveConsoleLog(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = unwrapExpression(call.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    callee.name.text === 'log' &&
    isUnshadowedGlobal(unwrapExpression(callee.expression), 'console', checker) &&
    call.arguments.every((argument) => ts.isStringLiteralLike(unwrapExpression(argument)))
  );
}

function applyCallEffect(
  node: CallExpression,
  direct: boolean,
  effect: AxiosNodeEffect,
  checker: CheckerAdapter,
  inspectLocalHelpers: boolean,
): void {
  const assignment = objectAssignMutation(node, effect.identity, checker);
  const mutation =
    assignment === 'none' && inspectLocalHelpers ? localHelperMutation(node, effect.identity, checker) : assignment;
  const definitelySetsTimeout =
    mutation === 'limited' &&
    direct &&
    !node.questionDotToken &&
    (assignment === 'limited' || node.arguments.length === 0);
  effect.calls ||= !definitelySetsTimeout && !isPrimitiveConsoleLog(node, checker) && !isInertHelperCall(node, checker);
  if (mutation === 'none') return;

  if (mutation === 'defaults') effect.identity = 'maybe';
  // Object.assign may write through an alias captured before or after a replacement.
  const written =
    assignment === 'limited'
      ? timeoutTargetIdentity(unwrapExpression(node.arguments[0]), effect.identity, checker)
      : effect.identity;
  if (definitelySetsTimeout && written === 'original') effect.timeout = 'limited';
  else if (!definitelySetsTimeout && assignment !== 'defaults') effect.timeout = 'unknown';
  effect.mutates = true;
}

function unaryMutationTarget(node: Node): Expression | undefined {
  if (ts.isDeleteExpression(node)) return node.expression;
  if (ts.isPostfixUnaryExpression(node)) return node.operand;
  if (
    ts.isPrefixUnaryExpression(node) &&
    (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken)
  )
    return node.operand;
}

function replacementIdentity(node: BinaryExpression, direct: boolean, checker: CheckerAdapter): DefaultsIdentity {
  if (!direct || node.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return 'maybe';
  const replacement = unwrapExpression(node.right);
  if (ts.isObjectLiteralExpression(replacement)) return 'replaced';
  return boundDefaultsIdentity(replacement, checker) ?? 'maybe';
}

function boundDefaultsIdentity(expression: Expression, checker: CheckerAdapter): DefaultsIdentity | undefined {
  if (!ts.isIdentifier(expression)) return;
  const binding = checker.getSymbolAtLocation(expression)?.declarations?.[0];
  return binding && defaultsBindings.get(binding);
}

function timeoutTargetIdentity(
  receiver: Expression,
  identity: DefaultsIdentity,
  checker: CheckerAdapter,
): DefaultsIdentity {
  if (!ts.isIdentifier(receiver)) return identity;
  return boundDefaultsIdentity(receiver, checker) ?? (identity === 'original' ? 'original' : 'maybe');
}

function positiveOrNullish(state: AxiosTimeoutState): boolean {
  return state === 'limited' || state === 'nullish' || state === 'limited-or-nullish';
}

function timeoutAfterAssignment(
  previous: AxiosTimeoutState,
  operator: BinaryExpression['operatorToken']['kind'],
  target: DefaultsIdentity,
  value: AxiosTimeoutState,
): AxiosTimeoutState {
  if (target === 'maybe') {
    // The write could hit the live defaults or the copied public property.
    return operator === ts.SyntaxKind.EqualsToken && value === 'limited' ? previous : 'unknown';
  }
  if (previous === 'limited-or-nullish') {
    if (operator === ts.SyntaxKind.QuestionQuestionEqualsToken || operator === ts.SyntaxKind.BarBarEqualsToken)
      return value === 'limited' ? 'limited' : positiveOrNullish(value) ? previous : 'unknown';
  }
  switch (operator) {
    case ts.SyntaxKind.EqualsToken:
      return value;
    case ts.SyntaxKind.BarBarEqualsToken:
      return previous === 'nullish' || previous === 'falsy' ? value : previous;
    case ts.SyntaxKind.QuestionQuestionEqualsToken:
      return previous === 'nullish' ? value : previous;
    default:
      return 'unknown';
  }
}

function applyAssignmentEffect(
  node: BinaryExpression,
  direct: boolean,
  effect: AxiosNodeEffect,
  checker: CheckerAdapter,
): void {
  const target = unwrapExpression(node.left);
  if (!isAxiosTimeoutMutationTarget(target, checker)) return;
  effect.mutates = true;
  if (isAxiosDefaultsMember(target, checker)) {
    // The exported property is a copy; bound Axios methods still use the original object.
    effect.identity = replacementIdentity(node, direct, checker);
    return;
  }
  if (
    (!ts.isPropertyAccessExpression(target) && !ts.isElementAccessExpression(target)) ||
    staticMemberName(target) !== 'timeout'
  ) {
    effect.timeout = 'unknown';
    return;
  }

  const targetIdentity = timeoutTargetIdentity(unwrapExpression(target.expression), effect.identity, checker);
  if (targetIdentity === 'replaced') return;
  if (!direct) {
    effect.timeout = 'unknown';
    return;
  }
  effect.timeout = timeoutAfterAssignment(
    effect.timeout,
    node.operatorToken.kind,
    targetIdentity,
    axiosTimeoutValue(node.right, checker),
  );
}

function simpleBranchTimeout(statement: Statement, checker: CheckerAdapter): AxiosTimeoutState {
  const body = ts.isBlock(statement) && statement.statements.length === 1 ? statement.statements[0] : statement;
  const assignment = ts.isExpressionStatement(body) ? unwrapExpression(body.expression) : undefined;
  if (!assignment || !ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken)
    return 'unknown';
  const target = unwrapExpression(assignment.left);
  if (!ts.isPropertyAccessExpression(target) && !ts.isElementAccessExpression(target)) return 'unknown';
  if (staticMemberName(target) !== 'timeout' || !isAxiosDefaultsMember(unwrapExpression(target.expression), checker))
    return 'unknown';
  const value = unwrapExpression(assignment.right);
  if (
    !ts.isNumericLiteral(value) &&
    value.kind !== ts.SyntaxKind.NullKeyword &&
    !isUnshadowedGlobal(value, 'undefined', checker)
  )
    return 'unknown';
  return axiosTimeoutValue(value, checker);
}

function joinBranchTimeouts(
  statement: Statement | Expression | VariableDeclaration,
  effect: AxiosNodeEffect,
  checker: CheckerAdapter,
): void {
  if (!ts.isIfStatement(statement) || !statement.elseStatement || effect.identity !== 'original') return;
  const thenTimeout = simpleBranchTimeout(statement.thenStatement, checker);
  const elseTimeout = simpleBranchTimeout(statement.elseStatement, checker);
  if (!positiveOrNullish(thenTimeout) || !positiveOrNullish(elseTimeout)) return;
  effect.timeout = thenTimeout === elseTimeout ? thenTimeout : 'limited-or-nullish';
}

function axiosTimeoutAfterNode(
  body: Statement | Expression | VariableDeclaration,
  previous: AxiosDefaultsState,
  checker: CheckerAdapter,
  inspectLocalHelpers = true,
): AxiosNodeEffect {
  const direct = ts.isExpressionStatement(body) ? unwrapExpression(body.expression) : undefined;
  const effect: AxiosNodeEffect = {
    timeout: previous.timeout,
    identity: previous.identity,
    mutates: false,
    calls: false,
  };
  forEachExecutedNode(body, (node) => {
    if (ts.isCallExpression(node)) {
      applyCallEffect(node, node === direct, effect, checker, inspectLocalHelpers);
      return;
    }
    if (ts.isNewExpression(node)) {
      effect.calls = true;
      return;
    }
    if (ts.isBinaryExpression(node)) {
      const operator = node.operatorToken.kind;
      if (operator >= ts.SyntaxKind.FirstAssignment && operator <= ts.SyntaxKind.LastAssignment)
        applyAssignmentEffect(node, node === direct, effect, checker);
      return;
    }
    const target = unwrapExpression(unaryMutationTarget(node));
    if (!target || !isAxiosTimeoutMutationTarget(target, checker)) return;
    if (isAxiosDefaultsMember(target, checker))
      effect.identity = node === direct && ts.isDeleteExpression(node) ? 'replaced' : 'maybe';
    else if (
      (ts.isPropertyAccessExpression(target) || ts.isElementAccessExpression(target)) &&
      timeoutTargetIdentity(unwrapExpression(target.expression), effect.identity, checker) !== 'replaced'
    )
      effect.timeout = 'unknown';
    effect.mutates = true;
  });
  joinBranchTimeouts(body, effect, checker);
  return effect;
}

function containingStatement(node: Node): { statement: Statement; scope: Block | SourceFile } | undefined {
  for (let ancestor = node; ancestor.parent; ancestor = ancestor.parent) {
    const scope = ancestor.parent;
    if (ts.isStatement(ancestor) && (ts.isBlock(scope) || ts.isSourceFile(scope)))
      return { statement: ancestor, scope };
  }
}

function moduleDefaultsForHandler(handler: Node, checker: CheckerAdapter): AxiosDefaultsState | undefined {
  const enclosing = containingStatement(handler);
  if (!enclosing || !ts.isSourceFile(enclosing.scope)) return;
  const { scope, statement } = enclosing;
  if (handler !== statement) {
    if (!ts.isArrowFunction(handler) && !ts.isFunctionExpression(handler)) return;
    let initializer: Node = handler;
    while (unwrapExpression(initializer.parent) === handler) initializer = initializer.parent;
    const declaration = initializer.parent;
    const directlyExported =
      ts.isExportAssignment(statement) && !statement.isExportEquals && statement.expression === initializer;
    const constantHandler =
      ts.isVariableDeclaration(declaration) &&
      declaration.initializer === initializer &&
      ts.isVariableDeclarationList(declaration.parent) &&
      Boolean(declaration.parent.flags & ts.NodeFlags.Const) &&
      declaration.parent.parent === statement;
    if (!directlyExported && !constantHandler) return;
  } else if (!ts.isFunctionDeclaration(handler)) {
    return;
  }

  const module = axiosTimeoutScope(scope, checker);
  const before = module.before.get(statement);
  // A handler may also be called while the module is still loading. A function declaration is hoisted, so setup
  // written below it still applies unless something may call it first.
  // A constant handler cannot run before its declaration; a hoisted one can run from the start.
  const hoisted = ts.isFunctionDeclaration(handler);
  const calledEarly = module.unlimitedCallEnd > (hoisted ? -1 : statement.pos);
  const limited = module.endsLimited && !calledEarly && (hoisted || before?.timeout === 'limited');
  const identity = before?.identity === module.identity ? module.identity : 'maybe';
  return { timeout: limited ? 'limited' : 'unknown', identity };
}

function recordDefaultsBinding(
  declaration: VariableDeclaration,
  identity: DefaultsIdentity,
  checker: CheckerAdapter,
): void {
  const initializer = unwrapExpression(declaration.initializer);
  if (!initializer || !(declaration.parent.flags & ts.NodeFlags.Const)) return;
  if (ts.isIdentifier(declaration.name) && isAxiosDefaultsMember(initializer, checker)) {
    defaultsBindings.set(declaration, identity);
  } else if (
    ts.isObjectBindingPattern(declaration.name) &&
    ts.isIdentifier(initializer) &&
    importsDefaultAxios(initializer, checker)
  ) {
    for (const binding of declaration.name.elements) {
      if (binding.initializer || binding.dotDotDotToken || !ts.isIdentifier(binding.name)) return;
      const key = staticPropertyName(binding.propertyName ?? binding.name);
      if (key === undefined) return;
      if (key === 'defaults') defaultsBindings.set(binding, identity);
    }
  }
}

function initialTimeoutState(scope: Block | SourceFile, checker: CheckerAdapter): AxiosDefaultsState {
  if (ts.isSourceFile(scope)) return { timeout: 'falsy', identity: 'original' };
  const unknown: AxiosDefaultsState = { timeout: 'unknown', identity: 'original' };
  if (ts.isFunctionLike(scope.parent)) return moduleDefaultsForHandler(scope.parent, checker) ?? unknown;
  const outer = containingStatement(scope);
  return (outer && axiosTimeoutScope(outer.scope, checker).before.get(outer.statement)) ?? unknown;
}

function mayCallWithoutLimit(next: AxiosNodeEffect, previous: AxiosDefaultsState): boolean {
  return next.calls && (next.mutates || previous.timeout !== 'limited');
}

function trackDeclarationList(
  declarations: readonly VariableDeclaration[],
  initial: AxiosDefaultsState,
  initializerLimits: Map<VariableDeclaration, boolean>,
  checker: CheckerAdapter,
): { state: AxiosDefaultsState; calledWithoutLimit: boolean } {
  let state = initial;
  let calledWithoutLimit = false;
  for (const declaration of declarations) {
    if (!declaration.initializer) continue;
    recordDefaultsBinding(declaration, state.identity, checker);
    // Walking from the declaration keeps an uncalled function initializer from counting as executed.
    const next = axiosTimeoutAfterNode(declaration, state, checker);
    initializerLimits.set(declaration, state.timeout === 'limited' && !next.mutates);
    calledWithoutLimit ||= mayCallWithoutLimit(next, state);
    state = next;
  }
  return { state, calledWithoutLimit };
}

function axiosTimeoutScope(scope: Block | SourceFile, checker: CheckerAdapter): AxiosTimeoutScope {
  const cached = defaultTimeoutScopes.get(scope);
  if (cached) return cached;

  let state = initialTimeoutState(scope, checker);
  const before = new Map<Statement, AxiosDefaultsState>();
  const initializerLimits = new Map<VariableDeclaration, boolean>();
  let unlimitedCallEnd = -1;
  for (const statement of scope.statements) {
    if (ts.isFunctionDeclaration(statement)) {
      before.set(statement, state);
      continue;
    }
    if (ts.isVariableStatement(statement)) {
      const declarations = statement.declarationList.declarations;
      if (declarations.length > 1) {
        before.set(statement, state);
        const next = trackDeclarationList(declarations, state, initializerLimits, checker);
        unlimitedCallEnd = next.calledWithoutLimit ? statement.end : unlimitedCallEnd;
        state = next.state;
        continue;
      }
      if (declarations.length === 1) recordDefaultsBinding(declarations[0], state.identity, checker);
    }
    const next = axiosTimeoutAfterNode(statement, state, checker);
    before.set(
      statement,
      next.mutates && !ts.isBlock(statement) ? { timeout: 'unknown', identity: next.identity } : state,
    );
    if (mayCallWithoutLimit(next, state)) unlimitedCallEnd = statement.end;
    state = next;
  }
  const evidence = {
    before,
    initializerLimits,
    endsLimited: state.timeout === 'limited',
    unlimitedCallEnd,
    identity: state.identity,
  };
  defaultTimeoutScopes.set(scope, evidence);
  return evidence;
}

function hasPriorAxiosTimeout(call: CallExpression, receiver: Identifier, checker: CheckerAdapter): boolean {
  if (!importsDefaultAxios(receiver, checker)) return false;
  const enclosing = containingStatement(call);
  if (!enclosing) return false;
  const { scope, statement } = enclosing;
  for (
    let child: Node = call, ancestor = call.parent;
    ancestor !== statement;
    child = ancestor, ancestor = ancestor.parent
  ) {
    if (ts.isArrowFunction(ancestor) && ancestor.body === child && !ts.isBlock(ancestor.body)) {
      const defaults = moduleDefaultsForHandler(ancestor, checker);
      if (defaults?.timeout !== 'limited') return false;
      // A concise body has no statement boundary to prove whether a write precedes the call.
      let mutates = conciseBodyMutations.get(ancestor.body);
      if (mutates === undefined) {
        mutates = axiosTimeoutAfterNode(ancestor.body, defaults, checker).mutates;
        conciseBodyMutations.set(ancestor.body, mutates);
      }
      return !mutates;
    }
    if (ts.isFunctionLike(ancestor)) return false;
    if (
      ts.isVariableDeclaration(ancestor) &&
      ts.isVariableStatement(statement) &&
      ancestor.parent === statement.declarationList
    ) {
      const limited = axiosTimeoutScope(scope, checker).initializerLimits.get(ancestor);
      if (limited !== undefined) return limited;
    }
  }
  return axiosTimeoutScope(scope, checker).before.get(statement)?.timeout === 'limited';
}

export { hasPriorAxiosTimeout, importsDefaultAxios, isDefaultAxios };
