import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { packageRoot } from '../../lib/shared/package-root.js';

// Elapsed wall-clock time compared with a fixed number fails whenever a shared CI runner is busy, as several such
// budgets did on main. A speed test compares two input sizes with assertLinearTime (test/shared/linear-time.ts), which
// scripts/run-tests.ts also runs apart from the parallel suites.
// Each entry counts the budgets it allows, so a further budget in the same file still fails.
const allowedBudgets = new Map([
  [
    'test/performance/schema-prisma.test.ts',
    {
      budgets: 1,
      reason:
        'The 500 ms budget is about 100 times the parse time, and it guards the absolute cost of a large schema, ' +
        'which a growth ratio does not measure.',
    },
  ],
]);

const thisFile = 'test/shared/timing-budgets.test.ts';
// Folders the tsconfig excludes hold fixture sources, not test code.
const skippedFolders = new Set(['node_modules', 'test/performance/fixtures', 'test/performance/integration/orms']);

const clock = String.raw`(?:performance\.now|Date\.now|process\.hrtime\.bigint)\(\)`;
// The optional parenthesis covers a subtraction wrapped before the comparison: `(Date.now() - started) < 50`.
const elapsedComparison = new RegExp(String.raw`${clock}\s*-\s*[\w$.]+\s*(?:\)\s*)?[<>]`, 'g');
// The same with the bound on the left; the lookbehind skips an arrow function returning the value.
const reversedComparison = new RegExp(String.raw`(?<!=)[<>]=?\s*\(?\s*${clock}\s*-`, 'g');
// A declaration may carry a type annotation and wrap the subtraction in parentheses.
const elapsedVariable = new RegExp(
  String.raw`\b(?:const|let|var)\s+([\w$]+)\s*(?::[^=;]+)?=\s*\(?\s*${clock}\s*-\s*[\w$.]+`,
  'g',
);

/** Identifiers contain only word characters and `$`, so `$` is the one character to escape. */
function identifierPattern(name: string): string {
  return name.replaceAll('$', () => String.raw`\$`);
}

/** Counts the comparisons of an elapsed time, inline or through a variable, with a bound on either side. */
function wallClockBudgets(source: string): number {
  const inline =
    Array.from(source.matchAll(elapsedComparison)).length + Array.from(source.matchAll(reversedComparison)).length;
  // The lookbehind skips an arrow function returning the value, as in `() => took`.
  const named = Array.from(source.matchAll(elapsedVariable), ([, name]) => identifierPattern(name)).map(
    (name) =>
      Array.from(
        source.matchAll(new RegExp(String.raw`(?<![\w$.])${name}\s*[<>]|(?<![=<>])[<>]=?\s*${name}(?![\w$])`, 'g')),
      ).length,
  );
  return named.reduce((total, count) => total + count, inline);
}

function hasWallClockBudget(source: string): boolean {
  return wallClockBudgets(source) > 0;
}

// A fixed sleep before an assertion bets that a child process, watcher or server finishes in that time, which a busy
// macOS or Windows runner loses, as several such waits did on main. Wait for the event itself with a polling loop or
// the `until` helper (test/editor/lsp-client.ts). A wait inside `until` or a loop that ends on the event or a deadline
// is polling, and the rule ignores it; a loop that gives up after a fixed number of attempts is a hidden budget.
// Each entry is an upper bound on the fixed waits a file keeps, so removing one never fails this test.
const pendingConversion = 'pre-existing; convert to `until` when touched';
const allowedFixedWaits = new Map([
  [
    'test/agent-hooks/edit-hook.test.ts',
    { waits: 1, reason: 'Proves a stopped descendant never finishes, and an absence takes elapsed time to show.' },
  ],
  [
    'test/editor/language-server.test.ts',
    {
      waits: 2,
      reason:
        'One wait outlasts the scan debounce to prove no second watcher starts; the 100 ms one is ' +
        pendingConversion +
        '.',
    },
  ],
  [
    'test/performance/bench-scanner.test.ts',
    { waits: 1, reason: 'The 35 ms wait is the module load being measured, not a wait for another process.' },
  ],
  [
    'test/shared/check-watch.test.ts',
    { waits: 1, reason: 'Proves the watcher does not relaunch while the old process group lives, an absence.' },
  ],
  ['test/shared/system/windows-orphans.test.ts', { waits: 6, reason: pendingConversion }],
]);

// `setTimeout` covers both the promise form from node:timers/promises and the callback inside `new Promise`.
const waitHelpers = new Set(['setTimeout', 'delay', 'sleep', 'pause', 'wait']);
const shortestFlaggedWaitMs = 20;

/** Literal milliseconds, or a same-file `const name = <number>`; any other expression is not a fixed wait. */
function literalMilliseconds(node: ts.Expression | undefined, constants: ReadonlyMap<string, number>) {
  if (node && ts.isNumericLiteral(node)) return Number(node.text);
  if (node && ts.isIdentifier(node)) return constants.get(node.text);
  return undefined;
}

function waitMilliseconds(awaited: ts.Expression, constants: ReadonlyMap<string, number>): number | undefined {
  if (ts.isCallExpression(awaited) && ts.isIdentifier(awaited.expression) && waitHelpers.has(awaited.expression.text)) {
    return literalMilliseconds(awaited.arguments[0], constants);
  }
  if (!ts.isNewExpression(awaited) || !ts.isIdentifier(awaited.expression) || awaited.expression.text !== 'Promise') {
    return undefined;
  }
  // Only a timer that resolves the promise is a sleep; one that rejects it is a timeout guard around a real event.
  const [executor] = awaited.arguments ?? [];
  if (!executor || !(ts.isArrowFunction(executor) || ts.isFunctionExpression(executor))) return undefined;
  const resolve = executor.parameters[0]?.name;
  if (!resolve || !ts.isIdentifier(resolve)) return undefined;
  let milliseconds: number | undefined;
  const visit = (node: ts.Node): void => {
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === 'setTimeout') {
      const [callback, delayArgument] = node.arguments;
      if (callback && ts.isIdentifier(callback) && callback.text === resolve.text) {
        milliseconds ??= literalMilliseconds(delayArgument, constants);
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(executor.body);
  return milliseconds;
}

function functionName(node: ts.SignatureDeclaration): string | undefined {
  if (node.name && ts.isIdentifier(node.name)) return node.name.text;
  const { parent } = node;
  return ts.isVariableDeclaration(parent) && ts.isIdentifier(parent.name) ? parent.name.text : undefined;
}

const relationalOperators = new Set([
  ts.SyntaxKind.LessThanToken,
  ts.SyntaxKind.LessThanEqualsToken,
  ts.SyntaxKind.GreaterThanToken,
  ts.SyntaxKind.GreaterThanEqualsToken,
]);

/** The variable a `for (let attempt = 0; ...)` loop declares. */
function loopVariable(loop: ts.ForStatement): string | undefined {
  const { initializer } = loop;
  if (!initializer || !ts.isVariableDeclarationList(initializer)) return undefined;
  const [declaration] = initializer.declarations;
  return declaration && ts.isIdentifier(declaration.name) ? declaration.name.text : undefined;
}

/** The fixed default of a parameter of the function around the loop, as in `steps = maxSteps`. */
function parameterDefault(loop: ts.ForStatement, side: ts.Expression, constants: ReadonlyMap<string, number>) {
  if (!ts.isIdentifier(side)) return undefined;
  for (let current = loop.parent; current; current = current.parent) {
    if (!ts.isFunctionLike(current)) continue;
    const parameter = current.parameters.find(({ name }) => ts.isIdentifier(name) && name.text === side.text);
    return literalMilliseconds(parameter?.initializer, constants);
  }
  return undefined;
}

/**
 * `attempt < 20`, `attempt < maxAttempts` or `attempt < steps` with a parameter `steps = maxAttempts` in the condition:
 * the loop gives up after a fixed count of waits. A parameter without a default is left alone, since only its callers
 * know the count.
 */
function isCountedLoop(loop: ts.ForStatement, constants: ReadonlyMap<string, number>): boolean {
  const counter = loopVariable(loop);
  if (!counter || !loop.condition) return false;
  const isCounter = (side: ts.Expression) => ts.isIdentifier(side) && side.text === counter;
  const isFixed = (side: ts.Expression) =>
    (literalMilliseconds(side, constants) ?? parameterDefault(loop, side, constants)) !== undefined;
  let counted = false;
  const visit = (node: ts.Node): void => {
    if (ts.isBinaryExpression(node) && relationalOperators.has(node.operatorToken.kind)) {
      const { left, right } = node;
      if ((isCounter(left) && isFixed(right)) || (isFixed(left) && isCounter(right))) counted = true;
    }
    ts.forEachChild(node, visit);
  };
  visit(loop.condition);
  return counted;
}

/**
 * A loop that ends on the awaited event or a deadline makes the wait part of a poll, as does an enclosing `until`.
 * A loop that gives up after a fixed count, or walks a collection, is a fixed budget of count times the wait.
 */
function isPolling(node: ts.Node, constants: ReadonlyMap<string, number>): boolean {
  for (let current = node.parent; current; current = current.parent) {
    if (ts.isWhileStatement(current) || ts.isDoStatement(current)) return true;
    if (ts.isForStatement(current) && !isCountedLoop(current, constants)) return true;
    if (ts.isFunctionLike(current)) return functionName(current) === 'until';
  }
  return false;
}

/** Counts awaited fixed waits of 20 ms or more outside a polling loop or `until`. */
function fixedWaits(source: string): number {
  const file = ts.createSourceFile('test.ts', source, ts.ScriptTarget.Latest, true);
  const constants = new Map<string, number>();
  const awaits: ts.AwaitExpression[] = [];
  const visit = (node: ts.Node): void => {
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && node.initializer) {
      if (ts.isNumericLiteral(node.initializer)) constants.set(node.name.text, Number(node.initializer.text));
    }
    if (ts.isAwaitExpression(node)) awaits.push(node);
    ts.forEachChild(node, visit);
  };
  visit(file);
  return awaits.filter((node) => {
    const milliseconds = waitMilliseconds(node.expression, constants);
    return milliseconds !== undefined && milliseconds >= shortestFlaggedWaitMs && !isPolling(node, constants);
  }).length;
}

function testSources(folder: string): string[] {
  const sources: string[] = [];
  for (const entry of fs.readdirSync(path.join(packageRoot, folder), { withFileTypes: true })) {
    const relative = `${folder}/${entry.name}`;
    if (entry.isDirectory()) {
      if (!skippedFolders.has(entry.name) && !skippedFolders.has(relative)) sources.push(...testSources(relative));
    } else if (entry.name.endsWith('.ts') && relative !== thisFile) sources.push(relative);
  }
  return sources;
}

test('the budget detector finds inline and named elapsed-time bounds', () => {
  assert.equal(hasWallClockBudget('assert.ok(performance.now() - started < 1000);'), true);
  assert.equal(hasWallClockBudget('assert.ok(Date.now() - t <= 50);'), true);
  assert.equal(hasWallClockBudget('assert.ok((performance.now() - started) < 1000);'), true);
  assert.equal(hasWallClockBudget('assert.ok(100 < performance.now() - started);'), true);
  assert.equal(hasWallClockBudget('assert.ok(1000 >= (Date.now() - started));'), true);
  assert.equal(hasWallClockBudget('report(() => Date.now() - started);'), false);
  assert.equal(hasWallClockBudget('const took = performance.now() - started;\nassert.ok(took < budget);'), true);
  assert.equal(hasWallClockBudget('const $took = Date.now() - started;\nassert.ok(limit > $took);'), true);
  assert.equal(hasWallClockBudget('let took = Date.now() - started;\nif (took > 500) assert.fail();'), true);
  assert.equal(hasWallClockBudget('const took = process.hrtime.bigint() - started;\nassert.ok(5n >= took);'), true);
  assert.equal(hasWallClockBudget('const took: number = performance.now() - started;\nassert.ok(took < 50);'), true);
  assert.equal(hasWallClockBudget('const took = (Date.now() - started);\nassert.ok(took < 50);'), true);
  assert.equal(hasWallClockBudget('const took = performance.now() - started;\nconsole.log(took.toFixed(1));'), false);
  assert.equal(hasWallClockBudget('const took = Date.now() - started;\nreport(() => took);'), false);
  assert.equal(hasWallClockBudget('if (Date.now() > deadline) throw new Error();'), false);
  assert.equal(hasWallClockBudget('await delay(Math.max(2000, Date.now() - started + 1000));'), false);
  assert.equal(
    wallClockBudgets(
      'const took = Date.now() - started;\nassert.ok(took < 500);\nassert.ok(Date.now() - started < 900);',
    ),
    2,
  );
});

test('tests assert growth instead of a fixed wall-clock budget', () => {
  const sources = testSources('test');
  assert.ok(sources.length > 0);
  const budgets = new Map(
    sources.map((source) => [source, wallClockBudgets(fs.readFileSync(path.join(packageRoot, source), 'utf8'))]),
  );
  assert.deepEqual(
    sources.filter((source) => (budgets.get(source) ?? 0) > (allowedBudgets.get(source)?.budgets ?? 0)),
    [],
    'Use assertLinearTime from test/shared/linear-time.ts instead of comparing elapsed time with a fixed number.',
  );
  assert.deepEqual(
    [...allowedBudgets].filter(([source, { budgets: allowed }]) => budgets.get(source) !== allowed),
    [],
    'Update allowlist entries whose budget count changed.',
  );
});

test('the fixed-wait detector finds awaited sleeps outside a poll', () => {
  assert.equal(fixedWaits('await new Promise((resolve) => setTimeout(resolve, 100));'), 1);
  assert.equal(fixedWaits('await new Promise((r) => { setTimeout(r, 1_500); });'), 1);
  assert.equal(fixedWaits('await setTimeout(2400);'), 1);
  assert.equal(fixedWaits('await delay(250);\nawait sleep(50);\nawait pause(20);'), 3);
  assert.equal(fixedWaits('const settleMs = 300;\nawait pause(settleMs);'), 1);
  assert.equal(fixedWaits('for (const item of items) test(item, async () => { await delay(100); });'), 1);
  assert.equal(fixedWaits('await delay(10);'), 0);
  assert.equal(
    fixedWaits("await new Promise((resolve, reject) => { setTimeout(() => reject(new Error('late')), 60000); });"),
    0,
  );
  assert.equal(fixedWaits('await delay(Math.max(2000, Date.now() - started + 1000));'), 0);
  assert.equal(fixedWaits('await pause(milliseconds);'), 0);
  assert.equal(
    fixedWaits("for (let attempt = 0; attempt < 20; attempt++) await delay(50);\nassert.fail('still running');"),
    1,
  );
  assert.equal(
    fixedWaits('const attempts = 20;\nfor (let attempt = 0; attempt < attempts; attempt++) await delay(50);'),
    1,
  );
  assert.equal(fixedWaits('for (let attempt = 0; !done() && 20 > attempt; attempt++) await delay(50);'), 1);
  assert.equal(
    fixedWaits(
      'const maxSteps = 100;\nconst stepMs = 50;\n' +
        'async function waitUntil(done, steps = maxSteps) {\n' +
        '  for (let step = 0; step < steps && !done(); step++) await delay(stepMs);\n}',
    ),
    1,
  );
  assert.equal(
    fixedWaits(
      'async function waitUntil(done, steps) {\n  for (let step = 0; step < steps; step++) await delay(50);\n}',
    ),
    0,
  );
  assert.equal(fixedWaits('for (const file of files) await delay(50);'), 1);
  assert.equal(fixedWaits('for (let attempt = 0; Date.now() < deadline; attempt++) await delay(50);'), 0);
  assert.equal(fixedWaits('for (;;) {\n  if (done()) break;\n  await delay(50);\n}'), 0);
  assert.equal(fixedWaits('do await delay(50);\nwhile (!done());'), 0);
  assert.equal(fixedWaits('while (!done()) {\n  await new Promise((resolve) => setTimeout(resolve, 25));\n}'), 0);
  assert.equal(fixedWaits('async function until(probe) { if (!probe()) await delay(25); }'), 0);
  assert.equal(fixedWaits('const until = async () => { await sleep(25); };'), 0);
  assert.equal(fixedWaits("const fixture = 'await delay(500);';"), 0);
  assert.equal(fixedWaits('const pause = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));'), 0);
});

test('tests wait for the event instead of a fixed sleep', () => {
  const sources = testSources('test');
  assert.ok(sources.length > 0);
  const waits = sources.map((source) => ({
    source,
    waits: fixedWaits(fs.readFileSync(path.join(packageRoot, source), 'utf8')),
  }));
  assert.deepEqual(
    waits.filter(({ source, waits: found }) => found > (allowedFixedWaits.get(source)?.waits ?? 0)),
    [],
    'Wait for the event with a polling loop or `until` (test/editor/lsp-client.ts) instead of a fixed sleep.',
  );
});
