import { ts } from '../../shared/analysis/compiler.js';
import { staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import type {
  CallExpression,
  Expression,
  NewExpression,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  VariableDeclaration,
  PropertyDeclaration,
} from 'typescript';
import type { PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';

const RULE_ID = 'retry-without-backoff';
const BULL_PACKAGES = ['bullmq', 'bull', '@types/bull'];
const BEE_QUEUE_PACKAGES = ['bee-queue', '@types/bee-queue'];
const PG_BOSS_PACKAGES = ['pg-boss'];
// How a finding is reported: by default, or contextual with a reason.
interface Verdict {
  contextualReason?: string;
}

const QUEUE_DEFAULTS_REASON =
  "The Queue's `defaultJobOptions` may set `backoff`, and its construction is not visible here or the binding may be reassigned.";
// Marks these findings so the retry-loop fix, which adds a wait in a catch block, skips them.
const QUEUE_CONFIG_DETAILS = { queueRetryConfig: true };
const PG_BOSS_DEFAULTS_REASON =
  'A job without `retryDelay` takes it from the queue (`createQueue`) or constructor options, which may set a delay.';

// The visible options object: a literal with no spread and no dynamic computed key, so every key
// is known.
function optionsLiteral(options: Expression | undefined): ObjectLiteralExpression | undefined {
  const literal = options && ts.skipOuterExpressions(options);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return;
  const known = literal.properties.every(
    (property) => !ts.isSpreadAssignment(property) && staticPropertyName(property.name) !== undefined,
  );
  return known ? literal : undefined;
}

function optionValue(options: ObjectLiteralExpression, name: string): Expression | undefined {
  for (const property of options.properties) {
    if (staticPropertyName(property.name) !== name) continue;
    if (ts.isPropertyAssignment(property)) return property.initializer;
    // A shorthand `{ attempts }` or a method still names the option, so it counts as set.
    return ts.isShorthandPropertyAssignment(property) ? property.name : options;
  }
}

function numberAtLeast(expression: Expression, minimum: number, context: PerformanceRuleContext) {
  const type = context.checker.getTypeAtLocation(expression);
  return type.isNumberLiteral() && typeof type.value === 'number' && type.value >= minimum;
}

function isStringType(type: TypeAdapter): boolean {
  const members = type.isUnion() ? (type.types ?? []) : [type];
  return members.length > 0 && members.every((member) => member.flags & ts.TypeFlags.StringLike);
}

// BullMQ `add(name, data, opts)`; bull also takes `add(data, opts)` with no name. A name typed as a
// union of string literals is still a name.
function bullAddOptions(call: CallExpression, context: PerformanceRuleContext) {
  const [first, second, third] = call.arguments;
  if (!first) return;
  return optionsLiteral(isStringType(context.checker.getTypeAtLocation(first)) ? third : second);
}

// A `const` variable or a `readonly` property: its initializer is the queue it holds.
function isFixedBinding(declaration: VariableDeclaration | PropertyDeclaration): boolean {
  if (ts.isVariableDeclaration(declaration)) return Boolean(declaration.parent.flags & ts.NodeFlags.Const);
  return Boolean(declaration.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ReadonlyKeyword));
}

// The `new Queue(...)` that initialises the variable or property `receiver` names.
function queueConstruction(receiver: Expression, context: PerformanceRuleContext): NewExpression | undefined {
  const target = ts.isPropertyAccessExpression(receiver) ? receiver.name : receiver;
  const symbol = context.checker.getSymbolAtLocation(target);
  const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  if (!declaration || !(ts.isVariableDeclaration(declaration) || ts.isPropertyDeclaration(declaration))) return;
  if (!isFixedBinding(declaration)) return;
  const initializer = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
  return initializer && ts.isNewExpression(initializer) ? initializer : undefined;
}

// Whether the Queue's defaultJobOptions leave backoff unset: `{}` when visibly so, a contextual
// reason when the construction is not visible, and undefined when they set or may set it.
function queueDefaultsVerdict(receiver: Expression, context: PerformanceRuleContext): Verdict | undefined {
  const construction = queueConstruction(ts.skipOuterExpressions(receiver), context);
  if (!construction) return { contextualReason: QUEUE_DEFAULTS_REASON };
  const args = construction.arguments;
  if (args?.some(ts.isSpreadElement)) return;
  const options = args?.[2] ?? args?.[1];
  // `new Queue(name)` and bull's `new Queue(name, redisUrl)` have no defaultJobOptions.
  if (!options || ts.isStringLiteralLike(options)) return {};
  const literal = optionsLiteral(options);
  if (!literal) return;
  const defaults = optionValue(literal, 'defaultJobOptions');
  if (!defaults) return {};
  const defaultOptions = optionsLiteral(defaults);
  return defaultOptions && !optionValue(defaultOptions, 'backoff') ? {} : undefined;
}

function checkBullAdd(call: CallExpression, callee: PropertyAccessExpression, context: PerformanceRuleContext) {
  if (callee.name.text !== 'add' || !context.isPackageType(callee.expression, BULL_PACKAGES, ['Queue'])) return;
  const options = bullAddOptions(call, context);
  if (!options || optionValue(options, 'backoff')) return;
  const attempts = optionValue(options, 'attempts');
  if (!attempts || !numberAtLeast(attempts, 2, context)) return;
  const verdict = queueDefaultsVerdict(callee.expression, context);
  if (!verdict) return;
  context.report(
    attempts.parent,
    RULE_ID,
    "This job is retried as soon as it fails: BullMQ and bull wait 0 ms between attempts unless `backoff` is set. Add `backoff: { type: 'exponential', delay: 1000 }` next to `attempts`.",
    verdict.contextualReason,
    QUEUE_CONFIG_DETAILS,
  );
}

// The method names of a call chain such as `queue.createJob(data).retries(3).save()`, from the
// outermost call down.
function chainOf(call: CallExpression): string[] {
  let top: CallExpression = call;
  while (
    ts.isPropertyAccessExpression(top.parent) &&
    ts.isCallExpression(top.parent.parent) &&
    top.parent.parent.expression === top.parent
  )
    top = top.parent.parent;
  const names: string[] = [];
  let current: Expression = top;
  while (ts.isCallExpression(current) && ts.isPropertyAccessExpression(current.expression)) {
    names.push(current.expression.name.text);
    current = current.expression.expression;
  }
  return names;
}

// bee-queue: `queue.createJob(data).retries(3).save()` with no `.backoff(...)`; its default
// strategy is 'immediate'. A job kept in a variable may get its backoff later, so only a chain that
// goes from createJob to save is checked.
function checkBeeQueueRetries(call: CallExpression, callee: PropertyAccessExpression, context: PerformanceRuleContext) {
  const [count] = call.arguments;
  if (callee.name.text !== 'retries' || !count || !numberAtLeast(count, 1, context)) return;
  if (!context.isPackageType(callee.expression, BEE_QUEUE_PACKAGES, ['Job'])) return;
  const names = chainOf(call);
  if (names[0] !== 'save' || names.at(-1) !== 'createJob' || names.includes('backoff')) return;
  context.report(
    callee.name,
    RULE_ID,
    "This job is retried as soon as it fails: bee-queue's default backoff strategy is 'immediate'. Chain `.backoff('exponential', 1000)` before `.save()`.",
    undefined,
    QUEUE_CONFIG_DETAILS,
  );
}

// pg-boss: `boss.send(name, data, { retryLimit })` with no `retryDelay` and no `retryBackoff`.
function checkPgBossSend(call: CallExpression, callee: PropertyAccessExpression, context: PerformanceRuleContext) {
  if (callee.name.text !== 'send' || !context.isPackageType(callee.expression, PG_BOSS_PACKAGES, ['PgBoss'])) return;
  const options = optionsLiteral(call.arguments[2]);
  if (!options || optionValue(options, 'retryDelay')) return;
  const retryBackoff = optionValue(options, 'retryBackoff');
  if (retryBackoff && ts.skipOuterExpressions(retryBackoff).kind !== ts.SyntaxKind.FalseKeyword) return;
  const retryLimit = optionValue(options, 'retryLimit');
  if (!retryLimit || !numberAtLeast(retryLimit, 1, context)) return;
  context.report(
    retryLimit.parent,
    RULE_ID,
    'This job is retried as soon as it fails: pg-boss waits 0 seconds between retries unless `retryDelay` or `retryBackoff` is set. Add `retryBackoff: true` with a `retryDelay`.',
    PG_BOSS_DEFAULTS_REASON,
    QUEUE_CONFIG_DETAILS,
  );
}

function checkQueueRetryConfig(call: CallExpression, context: PerformanceRuleContext): void {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  checkBullAdd(call, callee, context);
  checkBeeQueueRetries(call, callee, context);
  checkPgBossSend(call, callee, context);
}

export { checkQueueRetryConfig };
