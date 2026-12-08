// Signal effects that silently stop reacting or never settle: an async effect whose reactive reads come after its
// first `await` (Solid, Angular, Vue, Svelte 5), and a Solid effect that writes a signal it also reads.
import { ts } from '../performance/engine/compiler.js';
import {
  ANGULAR_MODULES,
  importedName,
  isVueImport,
  walkSkippingFunctions,
} from '../performance/frontend/frontend-helpers.js';
import { isAsyncFunction, isLoopStatement } from '../shared/analysis/ast-helpers.js';
import {
  SOLID_MODULES,
  declarationOf,
  getterCallee,
  isReactiveRead,
  isRuneFile,
  runeName,
  solidSignalBinding,
} from './signal-sources.js';
import type { SignalFramework } from './signal-sources.js';
import { findingAt } from './source-helpers.js';
import type { ArrowFunction, CallExpression, Expression, FunctionExpression, Node, SourceFile } from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';

interface Effect {
  framework: SignalFramework;
  name: string;
  callback: ArrowFunction | FunctionExpression;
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

// Solid 2 splits an effect into a tracked compute and an untracked effect function, so only the one-argument 1.x
// shape tracks everything its callback reads.
function solidEffectName(call: CallExpression, checker: CheckerAdapter): string | undefined {
  const name = importedName(call.expression, checker, SOLID_MODULES);
  return name && solidEffects.has(name) && call.arguments.length === 1 ? name : undefined;
}

function effectOf(call: CallExpression, checker: CheckerAdapter, runes: boolean): Effect | undefined {
  const argument = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!argument || !(ts.isArrowFunction(argument) || ts.isFunctionExpression(argument))) return;
  const solid = solidEffectName(call, checker);
  if (solid) return { framework: 'solid', name: solid, callback: argument };
  if (importedName(call.expression, checker, ANGULAR_MODULES) === 'effect')
    return { framework: 'angular', name: 'effect', callback: argument };
  const vue = [...vueEffects].find((name) => isVueImport(call.expression, checker, name));
  if (vue) return { framework: 'vue', name: vue, callback: argument };
  const rune = runes ? runeName(call.expression, checker) : undefined;
  if (rune && svelteEffects.has(rune)) return { framework: 'svelte', name: rune, callback: argument };
}

// Whether `node` runs every time `root` does: no branch, loop body, `catch`, `case` or right side of `&&`, `||` or `??`
// lies between them.
function runsUnconditionally(node: Node, root: Node): boolean {
  for (let child = node, parent = node.parent; child !== root && parent; child = parent, parent = parent.parent) {
    if (ts.isIfStatement(parent) && child !== parent.expression) return false;
    if (ts.isConditionalExpression(parent) && child !== parent.condition) return false;
    if (ts.isCaseClause(parent) || ts.isDefaultClause(parent) || ts.isCatchClause(parent)) return false;
    if (isLoopStatement(parent) && child === parent.statement) return false;
    // The incrementor runs only after a pass of the body, so not at all when the loop runs zero times.
    if (ts.isForStatement(parent) && child === parent.incrementor) return false;
    if (ts.isBinaryExpression(parent) && child === parent.right && isShortCircuit(parent.operatorToken.kind))
      return false;
  }
  return true;
}

function isShortCircuit(kind: number): boolean {
  return (
    kind === ts.SyntaxKind.AmpersandAmpersandToken ||
    kind === ts.SyntaxKind.BarBarToken ||
    kind === ts.SyntaxKind.QuestionQuestionToken
  );
}

// Where the callback first gives up control on every run: the end of its earliest-finishing unconditional `await`, or
// the iterable of a `for await`. Reads inside the awaited expression still run before the pause, and an `await` in
// one branch says nothing about a read in another.
function firstSuspension(body: Node): number | undefined {
  let earliest: number | undefined;
  walkSkippingFunctions(body, (node) => {
    if (!runsUnconditionally(node, body)) return;
    let end: number | undefined;
    if (ts.isAwaitExpression(node)) end = node.end;
    else if (ts.isForOfStatement(node) && node.awaitModifier) end = node.expression.end;
    if (end !== undefined && (earliest === undefined || end < earliest)) earliest = end;
  });
  return earliest;
}

function untrackedRead(effect: Effect, checker: CheckerAdapter): Node | undefined {
  const suspension = firstSuspension(effect.callback.body);
  if (suspension === undefined) return;
  let read: Node | undefined;
  walkSkippingFunctions(effect.callback.body, (node) => {
    if (read || node.pos < suspension) return;
    if (isReactiveRead(node, effect.framework, checker)) read = node;
  });
  return read;
}

function checkAsyncEffect(effect: Effect, sourceFile: SourceFile, file: string, checker: CheckerAdapter) {
  if (!isAsyncFunction(effect.callback)) return;
  const read = untrackedRead(effect, checker);
  if (!read) return;
  const text = read.getText(sourceFile);
  return findingAt(
    sourceFile,
    file,
    read,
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

// A value that differs on every run: a new array, object, RegExp or instance, string interpolation or arithmetic.
// Anything else, such as a literal, the getter itself or a call like `Math.min(count() + 1, 5)`, may settle, and the
// signal's equality check then stops the loop. An updater function counts by what it returns.
function isFreshValue(argument: Expression): boolean {
  const value = ts.skipOuterExpressions(argument);
  if (ts.isArrowFunction(value)) return !ts.isBlock(value.body) && isFreshValue(value.body);
  if (ts.isBinaryExpression(value)) return isArithmetic(value.operatorToken.kind);
  return (
    ts.isArrayLiteralExpression(value) ||
    ts.isObjectLiteralExpression(value) ||
    ts.isNewExpression(value) ||
    ts.isRegularExpressionLiteral(value) ||
    ts.isTemplateExpression(value)
  );
}

function topLevelExpressions(statement: Node): Expression[] {
  if (ts.isExpressionStatement(statement)) return [statement.expression];
  if (!ts.isVariableStatement(statement)) return [];
  return statement.declarationList.declarations.flatMap((declaration) =>
    declaration.initializer ? [declaration.initializer] : [],
  );
}

// The calls the effect makes unconditionally on every run.
function unconditionalCalls(callback: ArrowFunction | FunctionExpression): CallExpression[] {
  const statements = ts.isBlock(callback.body)
    ? callback.body.statements.flatMap(topLevelExpressions)
    : [callback.body];
  return statements.flatMap((expression) => {
    const call = ts.skipOuterExpressions(expression);
    return ts.isCallExpression(call) ? [call] : [];
  });
}

// A `return` or `throw` before the write can skip it; one after it cannot.
function mayExitBefore(callback: ArrowFunction | FunctionExpression, write: Node): boolean {
  let exits = false;
  walkSkippingFunctions(callback.body, (node) => {
    if ((ts.isReturnStatement(node) || ts.isThrowStatement(node)) && node.pos < write.pos) exits = true;
  });
  return exits;
}

// The getter declarations the effect reads synchronously, so its writes to them schedule it again.
function trackedGetters(callback: ArrowFunction | FunctionExpression, checker: CheckerAdapter): Set<Node> {
  const getters = new Set<Node>();
  walkSkippingFunctions(callback.body, (node) => {
    const callee = getterCallee(node);
    const declaration = callee && declarationOf(callee, checker);
    if (declaration && isReactiveRead(node, 'solid', checker)) getters.add(declaration);
  });
  return getters;
}

function selfTriggeringWrite(effect: Effect, checker: CheckerAdapter): CallExpression | undefined {
  if (effect.framework !== 'solid' || isAsyncFunction(effect.callback)) return;
  const getters = trackedGetters(effect.callback, checker);
  if (getters.size === 0) return;
  return unconditionalCalls(effect.callback).find((call) => {
    if (call.arguments.length !== 1 || !isFreshValue(call.arguments[0])) return false;
    if (mayExitBefore(effect.callback, call)) return false;
    const setter = solidSignalBinding(declarationOf(call.expression, checker), checker);
    // An options argument may set a custom `equals` that lets the write settle.
    if (setter?.index !== 1 || setter.call.arguments.length > 1) return false;
    return getters.has(setter.pattern.elements[0]);
  });
}

function checkSelfTriggeringEffect(effect: Effect, sourceFile: SourceFile, file: string, checker: CheckerAdapter) {
  const write = selfTriggeringWrite(effect, checker);
  if (!write) return;
  return findingAt(
    sourceFile,
    file,
    write,
    'solid-effect-writes-read-signal',
    `\`${effect.name}\` reads a signal and then sets it to a new value on every run, so the write schedules the effect again and it loops until Solid stops it with "Potential Infinite Loop". Derive the value with \`createMemo\`, read it with \`untrack\`, or guard the write.`,
  );
}

const frameworkMarkers = /solid-js|@angular\/core|vue|#imports|#app|watch(?:Post|Sync)?Effect|\$effect/;

function checkSignalEffects(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  if (!frameworkMarkers.test(sourceFile.text)) return [];
  const runes = isRuneFile(file);
  const findings: Finding[] = [];
  const visit = (node: Node): void => {
    const effect = ts.isCallExpression(node) ? effectOf(node, checker, runes) : undefined;
    if (effect) {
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
