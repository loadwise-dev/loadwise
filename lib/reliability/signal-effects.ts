// Signal effects that silently stop reacting or never settle: an async effect whose reactive reads come after its
// first `await` (Solid, Angular, Vue, Svelte 5), and a Solid effect that writes a signal it also reads.
import { staticMemberName } from '../shared/analysis/ast-semantics.js';
import { isDefaultLibrary, ts } from '../shared/analysis/compiler.js';
import {
  ANGULAR_MODULES,
  importedName,
  isVueImport,
  walkSkippingFunctions,
} from '../performance/frontend/frontend-helpers.js';
import { isReassigned } from '../security/taint/guards.js';
import { isAsyncFunction, isConstDeclaration, isLoopStatement } from '../shared/analysis/ast-helpers.js';
import {
  SOLID_MODULES,
  declarationOf,
  getterCallee,
  initializerCall,
  isReactiveRead,
  isRuneFile,
  keepsDefaultEquality,
  runeName,
  solidSignalBinding,
} from './signal-sources.js';
import type { SignalFramework } from './signal-sources.js';
import { MAX_ALIAS_DEPTH, findingAt } from './source-helpers.js';
import type {
  ArrowFunction,
  BreakOrContinueStatement,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  Node,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';

type EffectCallback = ArrowFunction | FunctionDeclaration | FunctionExpression;

interface Effect {
  call: CallExpression;
  framework: SignalFramework;
  name: string;
  callback: EffectCallback & { body: Node };
}

const solidEffects = new Set(['createEffect', 'createRenderEffect', 'createComputed']);
const vueEffects = new Set(['watchEffect', 'watchPostEffect', 'watchSyncEffect']);
const svelteEffects = new Set(['$effect', '$effect.pre']);

const asyncRuleIds: Record<SignalFramework, string> = {
  angular: 'angular-async-effect-callback',
  solid: 'solid-async-effect-callback',
  svelte: 'svelte-async-effect-callback',
  vue: 'vue-async-effect-callback',
};
const asyncAdvice: Record<SignalFramework, string> = {
  angular: 'Read the signals before the first await, or load the data with `resource()` or `rxResource()`.',
  solid: 'Read the signals before the first await, or load the data with `createResource`.',
  svelte:
    'Read the state before the first await and run the async work in a function the effect calls; a promise returned from `$effect` is not used as its teardown either.',
  vue: 'Read the refs before the first await, or use `watch()` with explicit sources.',
};

// A Solid 1.x initial value: a literal, or an array or object literal that is not a Solid 2 `{ effect, error }`
// bundle. A variable may hold a Solid 2 effect function, so it does not count.
function isInitialValue(argument: Expression): boolean {
  const value = ts.skipOuterExpressions(argument);
  if (ts.isObjectLiteralExpression(value))
    return value.properties.every(
      (property) =>
        property.name &&
        (ts.isIdentifier(property.name) || ts.isStringLiteral(property.name) || ts.isNumericLiteral(property.name)) &&
        property.name.text !== 'effect' &&
        property.name.text !== 'error',
    );
  if (ts.isPrefixUnaryExpression(value)) return ts.isNumericLiteral(value.operand);
  return (
    ts.isStringLiteral(value) ||
    ts.isNumericLiteral(value) ||
    ts.isArrayLiteralExpression(value) ||
    ts.isNoSubstitutionTemplateLiteral(value) ||
    [ts.SyntaxKind.TrueKeyword, ts.SyntaxKind.FalseKeyword, ts.SyntaxKind.NullKeyword].includes(value.kind) ||
    (ts.isIdentifier(value) && value.text === 'undefined')
  );
}

// Solid 2 splits an effect into a tracked compute and an untracked effect function, so only the 1.x shape, a callback
// with an optional initial value, tracks everything its callback reads.
function solidEffectName(call: CallExpression, checker: CheckerAdapter): string | undefined {
  const name = importedName(call.expression, checker, SOLID_MODULES);
  if (!name || !solidEffects.has(name)) return;
  return call.arguments.length === 1 || isInitialValue(call.arguments[1]) ? name : undefined;
}

// An inline callback, or one passed by name: `createEffect(sync)` with `function sync() {}` or `const sync = () => {}`.
function effectCallback(argument: Expression, checker: CheckerAdapter): Effect['callback'] | undefined {
  let value: Node | undefined = ts.skipOuterExpressions(argument);
  if (ts.isIdentifier(value)) {
    const declaration = declarationOf(value, checker);
    if (declaration && ts.isFunctionDeclaration(declaration)) value = declaration;
    else if (declaration && ts.isVariableDeclaration(declaration) && isConstDeclaration(declaration))
      value = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
    else return;
  }
  if (!value || !(ts.isArrowFunction(value) || ts.isFunctionExpression(value) || ts.isFunctionDeclaration(value)))
    return;
  return hasBody(value) ? value : undefined;
}

function hasBody(callback: EffectCallback): callback is Effect['callback'] {
  return callback.body !== undefined;
}

function effectOf(call: CallExpression, checker: CheckerAdapter, runes: boolean): Effect | undefined {
  const argument = call.arguments[0] && effectCallback(call.arguments[0], checker);
  if (!argument) return;
  const solid = solidEffectName(call, checker);
  if (solid) return { call, framework: 'solid', name: solid, callback: argument };
  if (importedName(call.expression, checker, ANGULAR_MODULES) === 'effect')
    return { call, framework: 'angular', name: 'effect', callback: argument };
  const vue = [...vueEffects].find((name) => isVueImport(call.expression, checker, name));
  if (vue) return { call, framework: 'vue', name: vue, callback: argument };
  const rune = runes ? runeName(call.expression, checker) : undefined;
  if (rune && svelteEffects.has(rune)) return { call, framework: 'svelte', name: rune, callback: argument };
}

// Whether `node` runs every time `root` does: no branch, loop body, `catch`, `case` or right side of `&&`, `||` or `??`
// lies between them.
function runsUnconditionally(node: Node, root: Node): boolean {
  for (let child = node, parent = node.parent; child !== root && parent; child = parent, parent = parent.parent) {
    if (ts.isIfStatement(parent) && child !== parent.expression) return false;
    if (ts.isConditionalExpression(parent) && child !== parent.condition) return false;
    // The receiver runs even when an optional chain skips its computed key or call arguments.
    if (ts.isOptionalChain(parent) && child !== parent.expression) return false;
    if (ts.isCaseClause(parent) || ts.isDefaultClause(parent) || ts.isCatchClause(parent)) return false;
    // A `do` body runs at least once, unless a `break` or `continue` cuts it short.
    if (isLoopStatement(parent) && child === parent.statement && !(ts.isDoStatement(parent) && !jumps(child)))
      return false;
    // The incrementor runs only after a pass of the body, so not at all when the loop runs zero times.
    if (ts.isForStatement(parent) && child === parent.incrementor) return false;
    if (ts.isBinaryExpression(parent) && child === parent.right && isShortCircuit(parent.operatorToken.kind))
      return false;
  }
  return true;
}

function jumps(statement: Node): boolean {
  let found = false;
  walkSkippingFunctions(statement, (node) => {
    if ((ts.isBreakStatement(node) || ts.isContinueStatement(node)) && jumpsOutside(node, statement)) found = true;
  });
  return found;
}

function jumpsOutside(node: BreakOrContinueStatement, scope: Node): boolean {
  for (let target = node.parent; target && target.pos >= scope.pos; target = target.parent) {
    if (node.label) {
      if (ts.isLabeledStatement(target) && target.label.text === node.label.text) return false;
    } else if (isLoopStatement(target) || (ts.isBreakStatement(node) && ts.isSwitchStatement(target))) {
      return false;
    }
    if (target === scope) break;
  }
  return true;
}

// Both branches must pause. The end of each branch's first pause also applies to reads within that branch.
function branchSuspensions(node: Node): Suspension[] {
  if (!ts.isIfStatement(node) || !node.elseStatement) return [];
  const branches = [node.thenStatement, node.elseStatement];
  const scopes = branches.map((branch) => (jumps(branch) ? undefined : firstSuspension(branch)));
  return scopes.every((scope): scope is Suspension[] => scope !== undefined && scope.length > 0) ? scopes.flat() : [];
}

// A catch can resume the callback without the pause if a preceding explicit throw reaches it.
function canSkipViaCatch(node: Node, position: number): boolean {
  for (
    let child = node, parent = node.parent;
    parent && !ts.isFunctionLike(parent);
    child = parent, parent = parent.parent
  ) {
    if (!ts.isTryStatement(parent) || parent.tryBlock !== child || !parent.catchClause) continue;
    let throwsBefore = false;
    walkSkippingFunctions(child, (candidate) => {
      if (candidate.end <= position && ts.isThrowStatement(candidate) && !isCaughtWithin(candidate, child))
        throwsBefore = true;
    });
    if (throwsBefore) return true;
  }
  return false;
}

interface Suspension {
  scope: Node;
  end: number;
}

function firstSuspension(body: Node): Suspension[] {
  const branchScopes: Suspension[] = [];
  let earliest: number | undefined;
  walkSkippingFunctions(body, (node) => {
    if (!runsUnconditionally(node, body)) return;
    let end: number | undefined;
    if (ts.isAwaitExpression(node)) end = node.end;
    else if (ts.isForOfStatement(node) && node.awaitModifier) end = node.expression.end;
    else {
      const branches = branchSuspensions(node);
      if (branches.length > 0) {
        branchScopes.push(...branches);
        end = node.end;
      }
    }
    if (end !== undefined && (earliest === undefined || end < earliest) && !canSkipViaCatch(node, end)) earliest = end;
  });
  if (earliest === undefined) return [];
  return [{ scope: body, end: earliest }, ...branchScopes];
}

function afterSuspension(node: Node, suspensions: readonly Suspension[]): boolean {
  return suspensions.some(({ scope, end }) => node.pos >= end && node.end <= scope.end);
}

// What a reactive read depends on: the getter, ref, rune or class field, plus the property of a Vue reactive object.
function readSource(node: Node, framework: SignalFramework, checker: CheckerAdapter): [Node | undefined, string] {
  const callee = getterCallee(node);
  if (callee) return [declarationOf(callee, checker), ''];
  if (ts.isPropertyAccessExpression(node)) {
    if (framework === 'svelte') return [declarationOf(node.name, checker), ''];
    return [declarationOf(node.expression, checker), node.name.text];
  }
  if (ts.isElementAccessExpression(node)) {
    const member = staticMemberName(node) ?? '[' + node.argumentExpression.getText() + ']';
    return [declarationOf(node.expression, checker), member];
  }
  return [declarationOf(node, checker), ''];
}

// The sources read on every path through this scope before its first pause. The effect tracks those, so reading one again after the pause
// is the usual stale-response guard (`if (userId() === id) …`) rather than an untracked dependency.
function sourcesReadBeforePause(
  framework: SignalFramework,
  { scope, end }: Suspension,
  checker: CheckerAdapter,
): Map<Node, Set<string>> {
  const sources = new Map<Node, Set<string>>();
  walkSkippingFunctions(scope, (node) => {
    if (node.end > end || !runsUnconditionally(node, scope)) return;
    if (!isReactiveRead(node, framework, checker)) return;
    const [declaration, member] = readSource(node, framework, checker);
    if (!declaration) return;
    const members = sources.get(declaration) ?? new Set<string>();
    members.add(member);
    sources.set(declaration, members);
  });
  return sources;
}

function untrackedRead(effect: Effect, checker: CheckerAdapter): Node | undefined {
  const suspensions = firstSuspension(effect.callback.body);
  if (suspensions.length === 0) return;
  // A read before a branch's await is tracked within that branch only. A branch entered
  // after an earlier suspension cannot add dependencies to the effect.
  const trackedSources = suspensions
    .filter(({ scope }) => !afterSuspension(scope, suspensions))
    .map((pause) => ({ scope: pause.scope, sources: sourcesReadBeforePause(effect.framework, pause, checker) }));
  const isTracked = (node: Node) => {
    const [declaration, member] = readSource(node, effect.framework, checker);
    return (
      declaration !== undefined &&
      trackedSources.some(
        ({ scope, sources }) => node.pos >= scope.pos && node.end <= scope.end && sources.get(declaration)?.has(member),
      )
    );
  };
  let read: Node | undefined;
  walkSkippingFunctions(effect.callback.body, (node) => {
    if (read || !afterSuspension(node, suspensions)) return;
    if (isReactiveRead(node, effect.framework, checker) && !isTracked(node)) read = node;
  });
  return read;
}

function isShortCircuit(kind: number): boolean {
  return (
    kind === ts.SyntaxKind.AmpersandAmpersandToken ||
    kind === ts.SyntaxKind.BarBarToken ||
    kind === ts.SyntaxKind.QuestionQuestionToken
  );
}

function checkAsyncEffect(effect: Effect, sourceFile: SourceFile, file: string, checker: CheckerAdapter) {
  if (!isAsyncFunction(effect.callback)) return;
  const read = untrackedRead(effect, checker);
  if (!read) return;
  const text = read.getText();
  return findingAt(
    sourceFile,
    file,
    read.getSourceFile() === sourceFile ? read : effect.call,
    asyncRuleIds[effect.framework],
    `\`${text}\` is read after an \`await\` in an async \`${effect.name}\` callback, and the effect tracks only what it reads before the first await, so it does not re-run when this value changes. ${asyncAdvice[effect.framework]}`,
  );
}

// --- solid-effect-writes-read-signal ---

// Kinds are read at call time: the native engine numbers them differently from bundled TypeScript.
function isArithmetic(kind: number): boolean {
  return [
    ts.SyntaxKind.PlusToken,
    ts.SyntaxKind.MinusToken,
    ts.SyntaxKind.AsteriskToken,
    ts.SyntaxKind.SlashToken,
    ts.SyntaxKind.PercentToken,
    ts.SyntaxKind.AsteriskAsteriskToken,
  ].includes(kind);
}

// The value a function returns on every run: its expression body, or the `return` that ends its block when every
// `return` in it gives a value.
function returnedValues(
  updater: ArrowFunction | FunctionExpression,
  checker: CheckerAdapter,
): Expression[] | undefined {
  if (!ts.isBlock(updater.body)) return [updater.body];
  const last = updater.body.statements.at(-1);
  if (!last || !ts.isReturnStatement(last)) return;
  const parameter = updater.parameters[0]?.name;
  const symbol = parameter && ts.isIdentifier(parameter) ? checker.getSymbolAtLocation(parameter) : undefined;
  if (symbol && isReassigned(updater.body, symbol, checker)) return;
  const values: Expression[] = [];
  let complete = true;
  walkSkippingFunctions(updater.body, (node) => {
    if (!ts.isReturnStatement(node)) return;
    if (node.expression) values.push(node.expression);
    else complete = false;
  });
  return complete ? values : undefined;
}

function asUpdater(argument: Expression): ArrowFunction | FunctionExpression | undefined {
  const value = ts.skipOuterExpressions(argument);
  return ts.isArrowFunction(value) || ts.isFunctionExpression(value) ? value : undefined;
}

// A value that differs on every run: a new array, object, RegExp or instance, or string interpolation or arithmetic
// over the signal being written. Numbers and strings compare by value, so arithmetic over other signals settles after
// one run. Anything else, such as a literal, the getter itself or a call like `Math.min(count() + 1, 5)`, may settle,
// and the signal's equality check then stops the loop. An updater function counts by what it returns, where its
// parameter stands for the written value.
function isFreshValue(
  argument: Expression,
  getter: Node,
  checker: CheckerAdapter,
  effectBody: Node,
  previous?: Node,
): boolean {
  const value = ts.skipOuterExpressions(argument);
  const updater = asUpdater(value);
  if (updater) {
    const values = returnedValues(updater, checker);
    const parameter = updater.parameters[0];
    return Boolean(
      values?.length && values.every((returned) => isFreshValue(returned, getter, checker, effectBody, parameter)),
    );
  }
  const computed =
    ts.isTemplateExpression(value) || (ts.isBinaryExpression(value) && isArithmetic(value.operatorToken.kind));
  if (computed) return readsWrittenValue(value, getter, checker, previous, { effectBody });
  return isNewReference(value);
}

interface AliasFollowing {
  effectBody: Node;
  aliasDepth?: number;
  followedAliases?: Map<Node, number>;
}

// Whether `value` reads the written getter (directly, through a memo input or through a `const` holding a read, as in
// `const current = count()`) or the updater's previous value.
function readsWrittenValue(
  value: Expression,
  getter: Node,
  checker: CheckerAdapter,
  previous: Node | undefined,
  { effectBody, aliasDepth = 0, followedAliases = new Map<Node, number>() }: AliasFollowing,
): boolean {
  const getters = new Set<Node>();
  collectGetters(value, checker, getters);
  if (getters.has(getter)) return true;
  let reads = false;
  walkSkippingFunctions(value, (node) => {
    if (reads || !ts.isIdentifier(node)) return;
    const declaration = declarationOf(node, checker);
    if (previous !== undefined && declaration === previous) reads = true;
    else if (
      aliasDepth < MAX_ALIAS_DEPTH &&
      isConstAlias(declaration) &&
      declaration.pos >= effectBody.pos &&
      declaration.end <= effectBody.end &&
      isFirstFollow(declaration, aliasDepth + 1, followedAliases)
    )
      reads = readsWrittenValue(declaration.initializer, getter, checker, previous, {
        effectBody,
        aliasDepth: aliasDepth + 1,
        followedAliases,
      });
  });
  return reads;
}

// An alias already followed at the same or a shallower depth found no read then and would find none again. Skipping it
// keeps a chain of aliases that each repeat the one before, `const b = a + a + a`, linear instead of multiplying.
function isFirstFollow(declaration: Node, depth: number, followedAliases: Map<Node, number>): boolean {
  const followedDepth = followedAliases.get(declaration);
  if (followedDepth !== undefined && followedDepth <= depth) return false;
  followedAliases.set(declaration, depth);
  return true;
}

function isConstAlias(declaration: Node | undefined): declaration is VariableDeclaration & { initializer: Expression } {
  return (
    declaration !== undefined &&
    ts.isVariableDeclaration(declaration) &&
    isConstDeclaration(declaration) &&
    declaration.initializer !== undefined
  );
}

function isNewReference(value: Expression): boolean {
  return (
    ts.isArrayLiteralExpression(value) ||
    ts.isObjectLiteralExpression(value) ||
    ts.isNewExpression(value) ||
    ts.isRegularExpressionLiteral(value)
  );
}

// `setReady(!ready())` or `setReady((ready) => !ready)`: a boolean that flips on every run never settles.
function isToggle(argument: Expression, getter: Node, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(argument);
  const updater = asUpdater(value);
  const parameter = updater?.parameters[0];
  const negated = (expression: Expression, matches: (operand: Expression) => boolean) => {
    const target = ts.skipOuterExpressions(expression);
    return (
      ts.isPrefixUnaryExpression(target) &&
      target.operator === ts.SyntaxKind.ExclamationToken &&
      matches(ts.skipOuterExpressions(target.operand))
    );
  };
  if (!updater) return negated(value, (operand) => getterDeclaration(operand, checker) === getter);
  if (!parameter || !ts.isIdentifier(parameter.name)) return false;
  const values = returnedValues(updater, checker);
  return Boolean(
    values?.length &&
    values.every((returned) =>
      negated(returned, (operand) => ts.isIdentifier(operand) && declarationOf(operand, checker) === parameter),
    ),
  );
}

function topLevelExpressions(statement: Node): Expression[] {
  if (ts.isExpressionStatement(statement)) return [statement.expression];
  if (ts.isReturnStatement(statement)) return statement.expression ? [statement.expression] : [];
  if (!ts.isVariableStatement(statement)) return [];
  return statement.declarationList.declarations.flatMap((declaration) =>
    declaration.initializer ? [declaration.initializer] : [],
  );
}

// The calls the effect makes unconditionally on every run.
function unconditionalCalls(callback: Effect['callback']): CallExpression[] {
  const statements = ts.isBlock(callback.body)
    ? callback.body.statements.flatMap(topLevelExpressions)
    : [callback.body];
  return statements.flatMap((expression) => {
    const call = ts.skipOuterExpressions(expression);
    return ts.isCallExpression(call) ? [call] : [];
  });
}

// A `throw` inside a `try` block whose `catch` handles it does not leave the effect.
function isCaughtWithin(exit: Node, root: Node): boolean {
  for (let child = exit, parent = exit.parent; parent && child !== root; child = parent, parent = parent.parent)
    if (ts.isTryStatement(parent) && parent.tryBlock === child && parent.catchClause) return true;
  return false;
}

// A `return` or `throw` that ends before the write can skip it; one after it, or the `return` that makes the write,
// cannot.
function mayExitBefore(callback: Effect['callback'], write: Node): boolean {
  let exits = false;
  walkSkippingFunctions(callback.body, (node) => {
    if (node.end > write.pos) return;
    if (ts.isReturnStatement(node) || (ts.isThrowStatement(node) && !isCaughtWithin(node, callback.body))) exits = true;
  });
  return exits;
}

function getterDeclaration(node: Node, checker: CheckerAdapter): Node | undefined {
  const callee = getterCallee(node);
  return callee && isReactiveRead(node, 'solid', checker) ? declarationOf(callee, checker) : undefined;
}

// Only extract a getter from a direct arithmetic transformation with a constant offset or nonzero scale.
function memoArithmeticInput(value: Expression, checker: CheckerAdapter): Expression | undefined {
  if (!ts.isBinaryExpression(value)) return;
  const left = ts.skipOuterExpressions(value.left);
  const right = ts.skipOuterExpressions(value.right);
  const leftLiteral = ts.isNumericLiteral(left);
  const literal = leftLiteral ? left : ts.isNumericLiteral(right) ? right : undefined;
  const getter = leftLiteral ? right : left;
  if (!literal || !getterDeclaration(getter, checker)) return;
  const number = Number(literal.text);
  if (!Number.isFinite(number)) return;
  const operator = value.operatorToken.kind;
  if (operator === ts.SyntaxKind.PlusToken || operator === ts.SyntaxKind.MinusToken) return getter;
  if (
    number !== 0 &&
    (operator === ts.SyntaxKind.AsteriskToken || (!leftLiteral && operator === ts.SyntaxKind.SlashToken))
  )
    return getter;
}

function isFreshMemoValue(value: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isNewExpression(value)) return isNewReference(value);
  // A user constructor can return a shared object. Require the default-library Date declaration.
  const constructor = ts.skipOuterExpressions(value.expression);
  if (!ts.isIdentifier(constructor) || constructor.text !== 'Date') return false;
  return (
    checker
      .getSymbolAtLocation(constructor)
      ?.declarations?.some((declaration) => isDefaultLibrary(checker, declaration.getSourceFile())) ?? false
  );
}

// A `createMemo` whose value changes whenever its inputs do stands for the signals it reads, so writing one of those
// signals changes the memo too. A memo that may settle, such as `count() > 5`, does not.
function memoInputs(declaration: Node, checker: CheckerAdapter, getters: Set<Node>): void {
  const call = initializerCall(declaration);
  const compute = call?.arguments[0] && asUpdater(call.arguments[0]);
  // The second argument is the memo's initial value. Equality options are third.
  const memoOptionsIndex = 2;
  if (!call || !compute || !keepsDefaultEquality(call, 'equals', checker, memoOptionsIndex)) return;
  const values = returnedValues(compute, checker)?.map((value) => ts.skipOuterExpressions(value));
  if (values?.length && values.every((value) => isFreshMemoValue(value, checker))) {
    collectGetters(compute.body, checker, getters);
  } else if (values?.length === 1) {
    const input = memoArithmeticInput(values[0], checker);
    if (input) collectGetters(input, checker, getters);
  }
}

function collectGetters(
  root: Node,
  checker: CheckerAdapter,
  getters: Set<Node>,
  suspensions: readonly Suspension[] = [],
): void {
  walkSkippingFunctions(root, (node) => {
    if (afterSuspension(node, suspensions)) return;
    const declaration = getterDeclaration(node, checker);
    if (!declaration || getters.has(declaration)) return;
    getters.add(declaration);
    memoInputs(declaration, checker, getters);
  });
}

// The getter declarations the effect reads synchronously, so its writes to them schedule it again. A setter runs its
// updater function straight away, so the updater's reads are tracked too.
function trackedGetters(effect: Effect, writes: CallExpression[], checker: CheckerAdapter): Set<Node> {
  const getters = new Set<Node>();
  collectGetters(effect.callback.body, checker, getters);
  for (const write of writes) {
    const updater = write.arguments[0] && asUpdater(write.arguments[0]);
    if (!updater) continue;
    const suspensions = isAsyncFunction(updater) ? firstSuspension(updater.body) : [];
    collectGetters(updater.body, checker, getters, suspensions);
  }
  return getters;
}

function selfTriggeringWrite(effect: Effect, checker: CheckerAdapter): CallExpression | undefined {
  if (effect.framework !== 'solid' || isAsyncFunction(effect.callback)) return;
  const writes = unconditionalCalls(effect.callback).flatMap((call) => {
    if (call.arguments.length !== 1) return [];
    const setter = solidSignalBinding(declarationOf(call.expression, checker), checker);
    return setter?.index === 1 ? [{ call, setter }] : [];
  });
  const getters = trackedGetters(
    effect,
    writes.map(({ call }) => call),
    checker,
  );
  if (getters.size === 0) return;
  return writes.find(({ call, setter }) => {
    // Options may set a custom `equals` that lets the write settle; a name alone does not.
    if (!keepsDefaultEquality(setter.call, 'equals', checker)) return false;
    const getter = setter.pattern.elements[0];
    if (!getters.has(getter)) return false;
    if (
      !isFreshValue(call.arguments[0], getter, checker, effect.callback.body) &&
      !isToggle(call.arguments[0], getter, checker)
    )
      return false;
    return !mayExitBefore(effect.callback, call);
  })?.call;
}

function checkSelfTriggeringEffect(effect: Effect, sourceFile: SourceFile, file: string, checker: CheckerAdapter) {
  const write = selfTriggeringWrite(effect, checker);
  if (!write) return;
  return findingAt(
    sourceFile,
    file,
    write.getSourceFile() === sourceFile ? write : effect.call,
    'solid-effect-writes-read-signal',
    `\`${effect.name}\` reads a signal and then sets it to a new value on every run, so the write schedules the effect again and it loops until Solid stops it with "Potential Infinite Loop". Derive the value with \`createMemo\`, read it with \`untrack\`, or guard the write.`,
  );
}

const frameworkMarkers = /solid-js|@angular\/core|vue|#imports|#app|watch(?:Post|Sync)?Effect|\$effect/;

function reassignedFunctions(sourceFile: SourceFile, checker: CheckerAdapter): Set<FunctionDeclaration> {
  const reassigned = new Set<FunctionDeclaration>();
  function visit(node: Node): void {
    if (ts.isIdentifier(node) && ts.isAssignmentTarget(node)) {
      const declaration = declarationOf(node, checker);
      if (declaration && ts.isFunctionDeclaration(declaration)) reassigned.add(declaration);
    }
    ts.forEachChild(node, visit);
  }
  visit(sourceFile);
  return reassigned;
}

function checkSignalEffects(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  if (!frameworkMarkers.test(sourceFile.text)) return [];
  const runes = isRuneFile(file);
  const findings: Finding[] = [];
  let reassigned: Set<FunctionDeclaration> | undefined;
  function isStable(callback: EffectCallback): boolean {
    if (!ts.isFunctionDeclaration(callback)) return true;
    reassigned ??= reassignedFunctions(sourceFile, checker);
    return !reassigned.has(callback);
  }
  const visit = (node: Node): void => {
    const effect = ts.isCallExpression(node) ? effectOf(node, checker, runes) : undefined;
    if (effect && isStable(effect.callback)) {
      const finding =
        checkAsyncEffect(effect, sourceFile, file, checker) ??
        checkSelfTriggeringEffect(effect, sourceFile, file, checker);
      if (finding) findings.push(finding);
    }
    ts.forEachChild(node, visit);
  };
  visit(sourceFile);
  return findings;
}

export { checkSignalEffects };
