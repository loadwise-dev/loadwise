import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { pathToFileURL } from 'node:url';
import { testFiles } from '../../scripts/test-files.js';
import { slowSuiteWeights, timingSuiteWeights } from '../../scripts/test-weights.js';
import { globExpression } from '../../lib/shared/system/glob.js';
import { packageRoot } from '../../lib/shared/package-root.js';

/** The runner's environment without the test context or an inherited `--expose-gc`, which would expose gc everywhere. */
function runnerEnvironment(): NodeJS.ProcessEnv {
  // Only the flag itself is removed, so quoted values of other options keep their quoting.
  const nodeOptions = process.env.NODE_OPTIONS?.replaceAll(/(^|\s)--expose-gc(?=\s|$)/g, '$1');
  return { ...process.env, NODE_TEST_CONTEXT: undefined, NODE_OPTIONS: nodeOptions };
}

// Opt-in suites that `npm test` deliberately leaves out.

const notRunByTestScript = new Set([
  // Needs Docker and LOADWISE_DOCKER_TESTS=1; run by hand.
  'test/performance/integration/db/db-docker.test.ts',
]);

// Folders the tsconfig excludes hold fixture sources, not tests; fixture projects may install node_modules.
const skippedFolders = new Set([
  'node_modules',
  'bench/recall/cases',
  'test/performance/fixtures',
  'test/performance/integration/orms',
]);

function testSources(folder: string): string[] {
  const sources: string[] = [];
  for (const entry of fs.readdirSync(path.join(packageRoot, folder), { withFileTypes: true })) {
    const relative = `${folder}/${entry.name}`;
    if (entry.isDirectory()) {
      if (!skippedFolders.has(entry.name) && !skippedFolders.has(relative)) sources.push(...testSources(relative));
    } else if (entry.name.endsWith('.test.ts')) sources.push(relative);
  }
  return sources;
}

const runnerGlobs = testFiles.map((glob) => ({ glob, expression: globExpression(glob) }));
const compiledTests = ['test', 'bench'].flatMap(testSources).map((source) => ({
  source,
  compiled: `dist/${source.replace(/\.ts$/, '.js')}`,
}));

test('every test file is run by a runner glob unless deliberately left out', () => {
  assert.ok(compiledTests.length > 0);
  const unmatched = compiledTests
    .filter(({ compiled }) => !runnerGlobs.some(({ expression }) => expression.test(compiled)))
    .map(({ source }) => source);
  assert.deepEqual(
    unmatched.filter((source) => !notRunByTestScript.has(source)),
    [],
  );
  assert.deepEqual(
    [...notRunByTestScript].filter((source) => !unmatched.includes(source)),
    [],
  );
});

test('a discovered test is assigned to just one runner glob', () => {
  const duplicate = compiledTests
    .filter(({ compiled }) => runnerGlobs.filter(({ expression }) => expression.test(compiled)).length > 1)
    .map(({ source }) => source);
  assert.deepEqual(duplicate, []);
});

test('every runner glob matches an existing test file', () => {
  const stale = runnerGlobs
    .filter(({ expression }) => !compiledTests.some(({ compiled }) => expression.test(compiled)))
    .map(({ glob }) => glob);
  assert.deepEqual(stale, []);
});

function runnerFixture(context: TestContext) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-test-runner-'));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const compiledScripts = path.join(packageRoot, 'dist', 'scripts');
  const linkedScripts = path.join(directory, 'linked-scripts');
  fs.symlinkSync(compiledScripts, linkedScripts, process.platform === 'win32' ? 'junction' : 'dir');
  const fixtures = testFiles.map((glob, index) => ({
    glob,
    name: `linked runner fixture ${index + 1}`,
    file: glob.replaceAll('*', 'runner-fixture'),
  }));
  for (const { file, name } of fixtures) {
    const compiled = path.join(directory, file);
    fs.mkdirSync(path.dirname(compiled), { recursive: true });
    fs.writeFileSync(compiled, `require('node:test')(${JSON.stringify(name)}, () => {});`);
  }
  fs.writeFileSync(path.join(directory, 'dist', 'test', 'manual-session.js'), '');

  const runTests = (...args: string[]) =>
    spawnSync(process.execPath, [path.join(linkedScripts, 'run-tests.js'), '--test-reporter=tap', ...args], {
      cwd: directory,
      encoding: 'utf8',
      env: runnerEnvironment(),
      // One Node process per glob; a loaded Windows runner has taken over 10 seconds for all of them.
      timeout: 60_000,
    });
  return { directory, fixtures, runTests };
}

test('the runner executes fixtures from every glob when invoked through a directory link', (context) => {
  const { fixtures, runTests } = runnerFixture(context);
  const run = runTests('--test-concurrency', '1');
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stderr);
  for (const { glob, name } of fixtures) {
    assert.match(run.stdout, new RegExp(`^ok \\d+ - ${name}$`, 'm'), glob);
  }
});

test('explicit files bypass suite discovery and preserve separate Node option values', (context) => {
  const { directory, fixtures, runTests } = runnerFixture(context);
  fs.mkdirSync(path.join(directory, 'test', 'shared'), { recursive: true });
  fs.writeFileSync(path.join(directory, 'test', 'manual-session.ts'), '');
  fs.writeFileSync(path.join(directory, 'test', 'shared', 'unbuilt.test.ts'), '');
  const selected = fixtures[0];
  for (const option of ['--test-name-pattern', '--test_name_pattern']) {
    const run = runTests(option, selected.name + '$', '--', selected.file);
    assert.ifError(run.error);
    assert.equal(run.status, 0, run.stderr);
    assert.match(run.stdout, new RegExp(`^ok \\d+ - ${selected.name}$`, 'm'));
    assert.match(run.stdout, /^# tests 1$/m);
  }
});

test('Node unhandled-rejection mode accepts separate and inline values before test files', (context) => {
  const { fixtures, runTests } = runnerFixture(context);
  const selected = fixtures[0];
  for (const args of [
    ['--unhandled-rejections', 'strict', selected.file],
    ['--unhandled-rejections=strict', '--', selected.file],
  ]) {
    const run = runTests('--test-concurrency', '1', '--test-name-pattern', selected.name + '$', ...args);
    assert.ifError(run.error);
    assert.equal(run.status, 0, run.stderr);
    assert.match(run.stdout, new RegExp(`^ok \\d+ - ${selected.name}$`, 'm'));
    assert.match(run.stdout, /^# tests 1$/m);
  }
});

test('explicit absolute and relative paths can be combined without the option separator', (context) => {
  const { directory, fixtures, runTests } = runnerFixture(context);
  const [absolute, relative] = fixtures;
  const run = runTests(path.join(directory, absolute.file), relative.file);
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stderr);
  assert.match(run.stdout, new RegExp(`^ok \\d+ - ${absolute.name}$`, 'm'));
  assert.match(run.stdout, new RegExp(`^ok \\d+ - ${relative.name}$`, 'm'));
  assert.match(run.stdout, /^# tests 2$/m);
});

test('linear-time suites run after the others with GC exposed, unless an option needs one process', (context) => {
  const { directory, fixtures, runTests } = runnerFixture(context);
  const [timingSuite, ordinarySuite] = fixtures;
  const reportGc = (name: string) =>
    `require('node:test')(${JSON.stringify(name)}, (t) => t.diagnostic('gc ' + typeof gc));`;
  // Split, so that this suite's own compiled file does not look like an import of the helper.
  const helperImport = ['// import { assertLinearTime } from', "'../shared/linear-time.js';"].join(' ');
  fs.writeFileSync(path.join(directory, timingSuite.file), `${helperImport}\n${reportGc(timingSuite.name)}`);
  fs.writeFileSync(path.join(directory, ordinarySuite.file), reportGc(ordinarySuite.name));
  // Without reporter options, the runner's default use; the shared helper always chooses the TAP reporter.
  const runWithoutReporter = (...options: string[]) => {
    const run = spawnSync(
      process.execPath,
      [path.join(directory, 'linked-scripts', 'run-tests.js'), ...options, '--', timingSuite.file, ordinarySuite.file],
      { cwd: directory, encoding: 'utf8', env: runnerEnvironment(), timeout: 60_000 },
    );
    assert.ifError(run.error);
    assert.equal(run.status, 0, run.stderr);
    return run.stdout;
  };
  // A caller's concurrency, in either form, applies to the parallel group without breaking the split.
  for (const options of [[], ['--test-concurrency=2'], ['--test-concurrency', '2']]) {
    const output = runWithoutReporter(...options);
    const ordinaryEnd = output.lastIndexOf(ordinarySuite.name);
    const timingStart = output.indexOf(timingSuite.name);
    assert.ok(ordinaryEnd >= 0 && timingStart > ordinaryEnd, output);
    assert.match(output.slice(0, timingStart), /gc undefined$/m, options.join(' '));
    assert.match(output.slice(timingStart), /gc function$/m, options.join(' '));
  }
  // Shared-process isolation, coverage and Node's own sharding all need every suite in one runner. Node 22 knows
  // isolation only by its experimental name, which later versions still accept.
  for (const options of [
    ['--experimental-test-isolation=none'],
    ['--experimental-test-isolation', 'none'],
    ['--experimental-test-coverage'],
    ['--test-shard=1/1'],
    ['--test_shard', '1/1'],
  ]) {
    const output = runWithoutReporter(...options);
    assert.match(output, /gc undefined$/m, options.join(' '));
    assert.doesNotMatch(output, /gc function/, options.join(' '));
  }

  // Two processes would print two TAP documents or rewrite a report file, so these runs keep one process.
  const report = path.join(directory, 'report.tap');
  for (const options of [[], [`--test-reporter-destination=${report}`], ['--test-reporter-destination', report]]) {
    fs.rmSync(report, { force: true });
    const together = runTests(...options, '--', timingSuite.file, ordinarySuite.file);
    assert.ifError(together.error);
    assert.equal(together.status, 0, together.stderr);
    const text = options.length ? fs.readFileSync(report, 'utf8') : together.stdout;
    assert.match(text, /^# tests 2$/m, options.join(' '));
    assert.doesNotMatch(text, /gc function/, options.join(' '));
  }
});

/** Runs the linked runner as if on Windows, where the full list of suites exceeds the command-line limit. */
function runAsWindows(directory: string, ...args: string[]) {
  const preload = path.join(directory, 'simulate-windows.mjs');
  fs.writeFileSync(preload, "Object.defineProperty(process, 'platform', { value: 'win32' });");
  const runner = path.join(directory, 'linked-scripts', 'run-tests.js');
  return spawnSync(process.execPath, ['--import', pathToFileURL(preload).href, runner, ...args], {
    cwd: directory,
    encoding: 'utf8',
    env: runnerEnvironment(),
    timeout: 60_000,
  });
}

test('discovered linear-time suites run last with GC exposed on Windows too', (context) => {
  const { directory, fixtures } = runnerFixture(context);
  const [timingSuite, ...ordinarySuites] = fixtures;
  const reportGc = (name: string) =>
    `require('node:test')(${JSON.stringify(name)}, (t) => t.diagnostic('gc ' + typeof gc));`;
  // Split, so that this suite's own compiled file does not look like an import of the helper.
  const helperImport = ['// import { assertLinearTime } from', "'../shared/linear-time.js';"].join(' ');
  fs.writeFileSync(path.join(directory, timingSuite.file), `${helperImport}\n${reportGc('timing suite')}`);
  const ordinaryNames = ordinarySuites.map((_, index) => `ordinary-${index}-suite`);
  for (const [index, { file }] of ordinarySuites.entries())
    fs.writeFileSync(path.join(directory, file), reportGc(ordinaryNames[index]));
  // Without reporter options, which would keep every suite in one process.
  const run = runAsWindows(directory);
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stderr);
  const timingStart = run.stdout.indexOf('timing suite');
  for (const name of ordinaryNames) {
    const ordinaryEnd = run.stdout.lastIndexOf(name);
    assert.ok(ordinaryEnd >= 0 && ordinaryEnd < timingStart, name);
  }
  assert.match(run.stdout.slice(0, timingStart), /gc undefined$/m);
  assert.doesNotMatch(run.stdout.slice(0, timingStart), /gc function/);
  assert.match(run.stdout.slice(timingStart), /gc function$/m);
});

test('a suite list over the Windows command-line limit runs as one brace pattern per folder', (context) => {
  const { directory, fixtures } = runnerFixture(context);
  const windowsCommandLineLimit = 32_767;
  const suiteCount = 260;
  // A long folder name makes every listed path long while each suite's own name stays short.
  const folder = path.join(directory, 'dist', 'test', 'shared', 'long-' + 'x'.repeat(120));
  fs.mkdirSync(folder);
  for (let index = 0; index < suiteCount; index++) {
    // Each suite reports the length of the command line that started it.
    fs.writeFileSync(
      path.join(folder, `suite-${index}.test.js`),
      `require('node:test')('long suite', (t) => t.diagnostic('argv ' + process.argv.join(' ').length));`,
    );
  }
  // One process keeps this many suites fast and lets each suite read the runner's own command line.
  const run = runAsWindows(directory, '--test-reporter=tap', '--experimental-test-isolation=none');
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stderr);
  assert.equal([...run.stdout.matchAll(/^ok \d+ - long suite$/gm)].length, suiteCount);
  for (const { name } of fixtures) assert.match(run.stdout, new RegExp(`^ok \\d+ - ${name}$`, 'm'));
  const lengths = [...run.stdout.matchAll(/^# argv (\d+)$/gm)].map((match) => Number(match[1]));
  assert.ok(lengths.length > 0 && lengths.every((length) => length < windowsCommandLineLimit), lengths.join(', '));
});

test('the parallel group takes its concurrency from LOADWISE_TEST_CONCURRENCY', (context) => {
  const { directory, fixtures } = runnerFixture(context);
  const runner = path.join(directory, 'linked-scripts', 'run-tests.js');
  // Without test isolation the fixture sees the actual Node options supplied by the runner.
  fs.writeFileSync(
    path.join(directory, fixtures[0].file),
    `require('node:test')('concurrency', (context) => context.diagnostic(process.execArgv.filter(option => option.startsWith('--test-concurrency=')).join(' ')));`,
  );
  const run = (concurrency: string) =>
    spawnSync(
      process.execPath,
      [runner, '--test-reporter=tap', '--experimental-test-isolation=none', fixtures[0].file],
      {
        cwd: directory,
        encoding: 'utf8',
        env: { ...runnerEnvironment(), LOADWISE_TEST_CONCURRENCY: concurrency },
        timeout: 60_000,
      },
    );
  const configured = run('3');
  assert.equal(configured.status, 0, configured.stderr);
  assert.match(configured.stdout, /^# --test-concurrency=3$/m);
  const maximum = run('16');
  assert.equal(maximum.status, 0, maximum.stderr);
  assert.match(maximum.stdout, /^# --test-concurrency=16$/m);
  for (const value of ['17', '9'.repeat(400)]) {
    const excessive = run(value);
    assert.equal(excessive.status, 1);
    assert.match(excessive.stderr, /LOADWISE_TEST_CONCURRENCY cannot exceed 16/);
  }
  const invalid = run('many');
  assert.equal(invalid.status, 1);
  assert.match(invalid.stderr, /LOADWISE_TEST_CONCURRENCY must be a positive whole number/);
});

test('the runner explains child launch errors, timeouts and termination signals', (context) => {
  const { directory, fixtures } = runnerFixture(context);
  const preload = path.join(directory, 'simulate-child-failure.mjs');
  // Inject the child result in an isolated runner process so the control also works on Windows.
  fs.writeFileSync(
    preload,
    `import childProcess from 'node:child_process';
import { syncBuiltinESMExports } from 'node:module';
childProcess.spawnSync = () => {
  if (process.env.RUNNER_CHILD_FAILURE === 'signal') return { status: null, signal: 'SIGTERM' };
  if (process.env.RUNNER_CHILD_FAILURE === 'timeout') {
    return { status: null, signal: 'SIGTERM', error: Object.assign(new Error(), { code: 'ETIMEDOUT' }) };
  }
  return { status: null, error: new Error('fixture could not spawn') };
};
syncBuiltinESMExports();`,
  );
  for (const [failure, diagnostic] of [
    ['launch', /Could not start the Node test runner: fixture could not spawn/],
    ['timeout', /^The Node test runner timed out after 3600000 ms\.\s*$/],
    ['signal', /The Node test runner terminated with signal SIGTERM/],
  ] as const) {
    const run = spawnSync(
      process.execPath,
      [
        '--import',
        pathToFileURL(preload).href,
        path.join(directory, 'linked-scripts', 'run-tests.js'),
        fixtures[0].file,
      ],
      {
        cwd: directory,
        encoding: 'utf8',
        env: { ...process.env, NODE_TEST_CONTEXT: undefined, RUNNER_CHILD_FAILURE: failure },
        timeout: 10_000,
        windowsHide: true,
      },
    );
    assert.ifError(run.error);
    assert.equal(run.status, 1, run.stderr);
    assert.match(run.stderr, diagnostic);
  }
});

test('test processes get a heap cap unless NODE_OPTIONS already sets one', (context) => {
  const { directory, fixtures } = runnerFixture(context);
  const reporter = fixtures[0];
  fs.writeFileSync(
    path.join(directory, reporter.file),
    `require('node:test')('heap', (t) => t.diagnostic('heap ' + require('node:v8').getHeapStatistics().heap_size_limit));`,
  );
  // V8 adds a platform-dependent overhead to --max-old-space-size, so compare against reference
  // children started with the same explicit flag instead of asserting absolute numbers.
  const heapLimit = (nodeArguments: string[], nodeOptions: string, configured: string) => {
    const run = spawnSync(process.execPath, [...nodeArguments, '--test-reporter=tap', reporter.file], {
      cwd: directory,
      encoding: 'utf8',
      env: {
        ...process.env,
        NODE_TEST_CONTEXT: undefined,
        NODE_OPTIONS: nodeOptions,
        LOADWISE_TEST_HEAP_MB: configured,
      },
      timeout: 30_000,
    });
    assert.ifError(run.error);
    assert.equal(run.status, 0, run.stderr);
    return Number(/^# heap (\d+)$/m.exec(run.stdout)?.[1]);
  };
  const runner = path.join(directory, 'linked-scripts', 'run-tests.js');
  const reference = (megabytes: number) => heapLimit(['--test', `--max-old-space-size=${megabytes}`], '', '');
  assert.equal(heapLimit([runner], '', ''), reference(4096), 'default cap');
  assert.equal(heapLimit([runner], '', '300'), reference(300), 'env override');
  assert.equal(heapLimit([runner], '--max-old-space-size=400', '300'), reference(400), 'existing NODE_OPTIONS wins');
});

test('an incremental build ignores orphaned tests and reports missing output for current sources', (context) => {
  const { directory, fixtures, runTests } = runnerFixture(context);
  for (const { file } of fixtures) {
    const source = path.join(directory, file.slice('dist/'.length).replace(/\.js$/, '.ts'));
    fs.mkdirSync(path.dirname(source), { recursive: true });
    fs.writeFileSync(source, '');
  }
  fs.writeFileSync(path.join(directory, 'test', 'manual-session.ts'), '');
  fs.writeFileSync(path.join(directory, 'dist', 'test', 'shared', 'moved.test.js'), 'throw Error("orphan ran");');
  const run = runTests();
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  for (const { glob, name } of fixtures) {
    assert.match(run.stdout, new RegExp(`^ok \\d+ - ${name}$`, 'm'), glob);
  }

  fs.writeFileSync(path.join(directory, 'test', 'shared', 'new.test.ts'), '');
  const missing = runTests();
  assert.ifError(missing.error);
  assert.equal(missing.status, 1);
  assert.match(missing.stderr, /Missing compiled test .*new\.test\.js/);
});

test('a compiled-only checkout needs a test inventory before sharding', (context) => {
  const { directory, fixtures, runTests } = runnerFixture(context);
  for (const { file } of fixtures) fs.unlinkSync(path.join(directory, file));
  for (const options of [[], ['--ci-shard=1/2']]) {
    const run = runTests(...options);
    assert.ifError(run.error);
    assert.equal(run.status, 1);
    assert.match(run.stderr, /No compiled tests found\. Run npm run build\./);
  }
});

test('CI sharding cannot be combined with Node sharding in either argument order', (context) => {
  const { fixtures, runTests } = runnerFixture(context);
  for (const options of [
    ['--ci-shard=1/1', '--test-shard=1/1'],
    ['--ci-shard=1/1', '--test_shard=1/1'],
    ['--test-shard', '1/1', '--ci-shard=1/1'],
  ]) {
    const run = runTests(...options, fixtures[0].file);
    assert.ifError(run.error);
    assert.equal(run.status, 1);
    assert.match(run.stderr, /--ci-shard cannot be combined with --test-shard/);
  }
});

test('CI shards run every suite exactly once from a compiled-only checkout', (context) => {
  const { fixtures, runTests } = runnerFixture(context);
  const names = [];
  for (const shardCount of [3, 4]) {
    const shardNames = [];
    for (let index = 1; index <= shardCount; index++) {
      const run = runTests(`--ci-shard=${index}/${shardCount}`);
      assert.ifError(run.error);
      assert.equal(run.status, 0, run.stderr);
      shardNames.push(
        ...Array.from(run.stdout.matchAll(/^ok \d+ - (linked runner fixture \d+)$/gm), (match) => match[1]),
      );
    }
    assert.deepEqual(shardNames.sort(), fixtures.map(({ name }) => name).sort(), `${shardCount} shards`);
    names.push(...shardNames);
  }
  assert.equal(names.length, fixtures.length * 2);
  const empty = runTests('--ci-shard=1/4294967296');
  assert.equal(empty.status, 0, empty.stderr);
  assert.equal(empty.stdout, '');
  const invalid = runTests('--ci-shard=4/3');
  assert.equal(invalid.status, 1);
  assert.match(invalid.stderr, /Expected --ci-shard/);
});

test('every weighted slow suite is a test file that a runner glob runs', () => {
  const compiledPaths = new Set(compiledTests.map(({ compiled }) => compiled));
  const missing = [...Object.keys(slowSuiteWeights), ...Object.keys(timingSuiteWeights)].filter(
    (name) => !compiledPaths.has(`dist/test/${name}.test.js`),
  );
  assert.deepEqual(missing, []);
});

test('CI shards hash the full name of explicit files without a .test.js suffix', (context) => {
  const { directory, runTests } = runnerFixture(context);
  const files = ['dist/test/shared/custom.js', 'dist/test/shared/cached.js'];
  fs.mkdirSync(path.join(directory, 'dist/test/shared'), { recursive: true });
  for (const file of files)
    fs.writeFileSync(path.join(directory, file), `require('node:test')('${path.basename(file)}', () => {});`);
  // Both paths used to hash as "shared/c". Their full names hash to different shards.
  const result = runTests('--ci-shard=1/2', ...files);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /ok \d+ - custom\.js/);
  assert.doesNotMatch(result.stdout, /ok \d+ - cached\.js/);
});

test('weighted CI shards keep each suite in one shard and spread the slow suites', (context) => {
  const { directory, runTests } = runnerFixture(context);
  const slowNames = [...Object.keys(slowSuiteWeights), ...Object.keys(timingSuiteWeights)];
  assert.equal(new Set(slowNames).size, slowNames.length, 'a suite has both parallel and timing weights');
  const lightNames = Array.from({ length: 40 }, (_, index) => `shared/light-${index}`);
  const suites = [...slowNames, ...lightNames].map((name) => {
    const file = `dist/test/${name}.test.js`;
    fs.mkdirSync(path.dirname(path.join(directory, file)), { recursive: true });
    fs.writeFileSync(
      path.join(directory, file),
      `require('node:test')(${JSON.stringify(`weighted ${name}`)}, () => {});`,
    );
    return { name, file };
  });
  const shardCount = 4;
  const assignments = new Map<string, number>();
  for (let index = 1; index <= shardCount; index++) {
    // Explicit files skip discovery, so only these need to exist; all weighted suites are among them.
    const run = runTests(`--ci-shard=${index}/${shardCount}`, ...suites.map(({ file }) => file));
    assert.ifError(run.error);
    assert.equal(run.status, 0, run.stderr);
    for (const [, name] of run.stdout.matchAll(/^ok \d+ - weighted (.+)$/gm)) {
      assert.equal(assignments.has(name), false, `${name} ran twice`);
      assignments.set(name, index);
    }
  }
  assert.deepEqual([...assignments.keys()].sort(), suites.map(({ name }) => name).sort());

  for (const weights of [slowSuiteWeights, timingSuiteWeights]) {
    const loads = Array.from({ length: shardCount }, () => 0);
    for (const [name, weight] of Object.entries(weights)) loads[(assignments.get(name) ?? 0) - 1] += weight;
    const largestWeight = Math.max(...Object.values(weights));
    assert.ok(Math.max(...loads) - Math.min(...loads) <= largestWeight, `slow suite loads ${loads.join(', ')}`);
  }
});

test('a comma shard list runs the union of those shards once, in one process', (context) => {
  const { fixtures, runTests } = runnerFixture(context);
  const ranNames = (...args: string[]) => {
    const run = runTests(...args);
    assert.ifError(run.error);
    assert.equal(run.status, 0, run.stderr);
    return Array.from(run.stdout.matchAll(/^ok \d+ - (linked runner fixture \d+)$/gm), (match) => match[1]);
  };
  const combined = ranNames('--ci-shard=1,3/4');
  const separate = [...ranNames('--ci-shard=1/4'), ...ranNames('--ci-shard=3/4')];
  assert.deepEqual([...combined].sort(), [...separate].sort());
  assert.equal(new Set(combined).size, combined.length, 'a suite ran twice');
  const rest = [...ranNames('--ci-shard=2,4/4'), ...combined];
  assert.deepEqual(rest.sort(), fixtures.map(({ name }) => name).sort());

  for (const option of ['--ci-shard=1,5/4', '--ci-shard=1,/4', '--ci-shard=,1/4']) {
    const invalid = runTests(option);
    assert.equal(invalid.status, 1, option);
    assert.match(invalid.stderr, /Expected --ci-shard/, option);
  }
});

test('an unmatched brace in a glob stays literal', () => {
  const unmatched = globExpression('{src/a');
  assert.equal(unmatched.test('{src/a'), true);
  assert.equal(unmatched.test('src/a'), false);
});

test('glob matcher keeps braces beyond the depth limit literal and paired', () => {
  const eightLevels = globExpression('{'.repeat(8) + 'a,b' + '}'.repeat(8));
  assert.equal(eightLevels.test('a'), true);
  assert.equal(eightLevels.test('b'), true);

  const unmatchedOpenings = globExpression('{'.repeat(8) + '{a,b}');
  assert.equal(unmatchedOpenings.test('{'.repeat(8) + 'a'), true);
  assert.equal(unmatchedOpenings.test('{'.repeat(8) + 'b'), true);

  const nineLevels = globExpression('{'.repeat(8) + 'a,{b,c}' + '}'.repeat(8));
  assert.equal(nineLevels.test('a'), true);
  assert.equal(nineLevels.test('{b,c}'), true);
  assert.equal(nineLevels.test('a}'), false);
  assert.equal(nineLevels.test('c}'), false);
});

test('glob brace alternatives may span folders and nest inside a path', () => {
  const spanning = globExpression('src/{a/b,c}.ts');
  assert.equal(spanning.test('src/a/b.ts'), true);
  assert.equal(spanning.test('src/c.ts'), true);
  assert.equal(spanning.test('src/a.ts'), false);

  const nestedInFolder = globExpression('test/{unit,{e2e,smoke}}/*.test.js');
  assert.equal(nestedInFolder.test('test/smoke/a.test.js'), true);
  assert.equal(nestedInFolder.test('test/{e2e/a.test.js'), false);

  assert.equal(globExpression('a}b').test('a}b'), true);
});

const withClasses = { characterClasses: true };

test('brackets stay literal unless character classes are enabled', () => {
  const literal = globExpression('src/[ab].js');
  assert.equal(literal.test('src/[ab].js'), true);
  assert.equal(literal.test('src/a.js'), false);
});

test('enabled character classes match one character within a folder and not the bracketed text', () => {
  const positive = globExpression('src/[ab].js', withClasses);
  assert.equal(positive.test('src/a.js'), true);
  assert.equal(positive.test('src/b.js'), true);
  assert.equal(positive.test('src/c.js'), false);
  assert.equal(positive.test('src/[ab].js'), false);

  const range = globExpression('test/v[0-9]/*.ts', withClasses);
  assert.equal(range.test('test/v2/a.ts'), true);
  assert.equal(range.test('test/vx/a.ts'), false);

  const backslashMember = globExpression(String.raw`a[\]b`, withClasses);
  assert.equal(backslashMember.test(String.raw`a\b`), true);
  assert.equal(backslashMember.test('a]b'), false);
});

test('negated character classes never cross a folder and keep a leading hyphen literal', () => {
  for (const negation of ['!', '^']) {
    const negated = globExpression(`foo[${negation}a]bar`, withClasses);
    assert.equal(negated.test('fooxbar'), true);
    assert.equal(negated.test('fooabar'), false);
    assert.equal(negated.test('foo/bar'), false);
  }

  const hyphen = globExpression('foo[!-0]bar', withClasses);
  assert.equal(hyphen.test('foo-bar'), false);
  assert.equal(hyphen.test('foo0bar'), false);
  assert.equal(hyphen.test('foo.bar'), true);

  assert.equal(globExpression('a[/]b', withClasses).test('a/b'), false);
});

test('empty, negation-only, unclosed and invalid character classes stay literal', () => {
  assert.equal(globExpression('foo[!]bar', withClasses).test('foo[!]bar'), true);
  assert.equal(globExpression('foo[!]bar', withClasses).test('fooxbar'), false);
  assert.equal(globExpression('a[]b', withClasses).test('a[]b'), true);
  assert.equal(globExpression('[z-a].ts', withClasses).test('[z-a].ts'), true);
  assert.equal(globExpression('[z-a].ts', withClasses).test('m.ts'), false);
  assert.equal(globExpression('unclosed[ab', withClasses).test('unclosed[ab'), true);
});

test('invalid classes keep their own metacharacters literal inside an alternative', () => {
  const expression = globExpression('src/{file[z-a{one,two}?],other}.ts', withClasses);
  assert.equal(expression.test('src/file[z-a{one,two}?].ts'), true);
  assert.equal(expression.test('src/file[z-aone1].ts'), false);
  assert.equal(expression.test('src/other.ts'), true);
  const slash = globExpression('src/[a/***].ts', withClasses);
  assert.equal(slash.test('src/[a/***].ts'), true);
  assert.equal(slash.test('src/[a/example].ts'), false);
});

test('repeated globstars still match zero or more folders outside character classes', () => {
  const expression = globExpression('src/***/**/file.ts', withClasses);
  assert.equal(expression.test('src/file.ts'), true);
  assert.equal(expression.test('src/app/tests/file.ts'), true);
  assert.equal(expression.test('src/otherfile.ts'), false);
});

test('braces and wildcards inside an enabled character class are class members', () => {
  const braceMembers = globExpression('{src,lib}/x[{,}].ts', withClasses);
  assert.equal(braceMembers.test('src/x{.ts'), true);
  assert.equal(braceMembers.test('lib/x,.ts'), true);
  assert.equal(braceMembers.test('lib/xa.ts'), false);

  const wildcardMember = globExpression('a[*?]b', withClasses);
  assert.equal(wildcardMember.test('a*b'), true);
  assert.equal(wildcardMember.test('axb'), false);

  const literalBrackets = globExpression('{src,lib}/x[{,}].ts');
  assert.equal(literalBrackets.test('src/x[].ts'), true);
  assert.equal(literalBrackets.test('src/x{.ts'), false);
});
