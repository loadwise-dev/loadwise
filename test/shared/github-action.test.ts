import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import type { SpawnSyncOptionsWithStringEncoding } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { pathToFileURL } from 'node:url';
import { parse } from 'yaml';
import { packageRoot } from '../../lib/shared/package-root.js';
import { tempDirectory } from './temp-project.js';
import { reviewFirstOptInConfig } from './show-review-first.js';

interface SarifResult {
  locations: { physicalLocation: { artifactLocation: { uri: string }; region: { startLine: number } } }[];
}

interface SarifReport {
  runs: { automationDetails: { id: string }; results: SarifResult[] }[];
}

const repository = packageRoot;
const action = path.join(repository, 'action.yml');
const runner = path.join(repository, 'dist/bin/github-action.js');
const stage = path.join(repository, 'dist/scripts/stage-action.js');

function runNode(script: string, args: readonly string[], options: Partial<SpawnSyncOptionsWithStringEncoding> = {}) {
  const result = spawnSync(process.execPath, [script, ...args], {
    encoding: 'utf8',
    windowsHide: true,
    ...options,
  });
  assert.equal(result.status, 0, result.stderr);
  return result;
}

// The sample's rules are hidden by default; the fixture shows them at their normal level unless a test needs the
// default visibility.
function fixture(context: TestContext, { showHiddenRules = true, gitRoot = true } = {}) {
  const directory = tempDirectory(context, 'loadwise-action-');
  const project = path.join(directory, 'example app');
  const scanLog = path.join(directory, 'scans');
  const outputFile = path.join(directory, 'step-outputs');
  const observerDir = path.join(directory, '.observer');
  const observer = path.join(observerDir, 'observe.cjs');
  if (gitRoot) fs.mkdirSync(path.join(directory, '.git'));
  fs.mkdirSync(project);
  fs.mkdirSync(observerDir);
  fs.writeFileSync(path.join(observerDir, 'package.json'), '{"type":"commonjs"}\n');
  fs.writeFileSync(
    observer,
    "const childProcess = require('node:child_process');\n" +
      'const spawn = childProcess.spawn;\n' +
      'childProcess.spawn = (command, args, options) => {\n' +
      "  if (args[0] === 'check' && process.env.LOADWISE_TEST_ABNORMAL_EXIT) {\n" +
      "    const output = args.includes('--json') ? JSON.stringify({performance: {findings: []}}) : '0 findings';\n" +
      "    return spawn(process.execPath, ['-e', 'console.log(process.argv[1]); process.exitCode = 3', output], options);\n" +
      '  }\n' +
      "  if (args[0] === 'check') require('node:fs').appendFileSync(process.env.LOADWISE_TEST_SCANS, 'scan\\n');\n" +
      '  return spawn(command, args, options);\n' +
      '};\n' +
      "require('node:module').syncBuiltinESMExports();\n",
  );
  fs.copyFileSync(path.join(repository, 'examples/slow.ts'), path.join(project, 'slow.ts'));
  fs.writeFileSync(path.join(project, 'tsconfig.json'), '{"include":["*.ts"]}');
  if (showHiddenRules) fs.writeFileSync(path.join(project, 'loadwise.config.json'), reviewFirstOptInConfig);
  return {
    directory,
    project,
    run(overrides: Record<string, string> = {}) {
      const result = runNode(runner, [], {
        cwd: directory,
        env: {
          ...process.env,
          GITHUB_STEP_SUMMARY: '',
          NODE_OPTIONS: `--require "${observer.replaceAll('\\', '/')}"`,
          LOADWISE_TEST_SCANS: scanLog,
          GITHUB_OUTPUT: outputFile,
          RUNNER_TEMP: directory,
          LOADWISE_CHECKERS: 'perf',
          LOADWISE_PATH: 'example app',
          LOADWISE_CHANGED_ONLY: 'false',
          LOADWISE_BASE_SHA: '',
          LOADWISE_FAIL_ON: '',
          LOADWISE_STRICT_COVERAGE: 'false',
          LOADWISE_UPLOAD_SARIF: 'true',
          LOADWISE_ANNOTATIONS: 'true',
          ...overrides,
        },
      });
      const outputs = Object.fromEntries(
        fs
          .readFileSync(outputFile, 'utf8')
          .trim()
          .split(/\r?\n/)
          .map((line) => line.split(/=(.*)/).slice(0, 2)),
      );
      const scans = fs.existsSync(scanLog) ? fs.readFileSync(scanLog, 'utf8').trim().split('\n').length : 0;
      return { ...result, outputs, scans };
    },
  };
}

function fixtureGit(directory: string, ...args: string[]) {
  const result = spawnSync('git', ['-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.com', ...args], {
    cwd: directory,
    encoding: 'utf8',
  });
  assert.equal(result.status, 0, result.stderr);
  return result.stdout.trim();
}

test('a changed-lines Action gate reports new copies of baselined findings', (context) => {
  const { project, run } = fixture(context);
  const git = (...args: string[]) => fixtureGit(project, ...args);
  const file = path.join(project, 'slow.ts');
  const original = fs.readFileSync(file, 'utf8');
  runNode(path.join(repository, 'dist/bin/loadwise.js'), ['check', '--only', 'perf', '--write-baseline'], {
    cwd: project,
  });
  git('init', '-q');
  git('add', '--', '.');
  git('commit', '-q', '-m', 'base');
  const base = git('rev-parse', 'HEAD');
  const copy = original.slice(original.indexOf('export function')).replace('visibleNames', 'otherNames');
  fs.appendFileSync(file, '\n' + copy);
  git('add', '--', 'slow.ts');
  git('commit', '-q', '-m', 'duplicate');
  const result = run({
    GITHUB_EVENT_NAME: 'push',
    LOADWISE_CHANGED_ONLY: 'true',
    LOADWISE_BASE_SHA: base,
    LOADWISE_BASELINE: 'loadwise-baseline.json',
    LOADWISE_FAIL_ON: 'all',
  });
  assert.equal(result.outputs['exit-code'], '1', result.stderr);
  assert.match(result.stdout, /slow\.ts/);
  const sarif: SarifReport = JSON.parse(fs.readFileSync(result.outputs['sarif-file'], 'utf8'));
  const results = sarif.runs[0].results;
  assert.ok(results.length > 0);
  for (const finding of results) {
    assert.ok(finding.locations[0].physicalLocation.region.startLine > original.split('\n').length);
  }
});

test('the Action wires a pull request base and falls back to a full scan from a shallow checkout', (context) => {
  const fixtureRun = fixture(context);
  const git = (...args: string[]) => fixtureGit(fixtureRun.project, ...args);
  git('init', '-q');
  git('add', '--', '.');
  git('commit', '-q', '-m', 'base');
  const base = git('rev-parse', 'HEAD');
  fs.writeFileSync(path.join(fixtureRun.project, 'later.ts'), 'export const version = 1;\n');
  git('add', '--', '.');
  git('commit', '-q', '-m', 'head');
  const filename = path.join(fixtureRun.directory, '.event.json');
  const changedOnly = {
    GITHUB_EVENT_PATH: filename,
    LOADWISE_CHANGED_ONLY: 'true',
    LOADWISE_UPLOAD_SARIF: 'false',
  };
  fs.writeFileSync(filename, JSON.stringify({ pull_request: { base: { sha: base } } }));
  const pullRequest = fixtureRun.run({ ...changedOnly, GITHUB_EVENT_NAME: 'pull_request' });
  assert.equal(pullRequest.outputs['exit-code'], '0', pullRequest.stderr);
  assert.doesNotMatch(pullRequest.stderr, /running a full scan/);
  assert.match(pullRequest.stdout, /Findings outside the changed lines are not checked in this run/);
  assert.doesNotMatch(pullRequest.stdout, /\d+ existing findings?/);
  assert.match(
    pullRequest.stdout,
    /Gating on changed lines only \(scope: changed\)\. Remove `changed-only` and set `scope: all` to gate on every finding\./,
  );

  const defaulted = fixtureRun.run({
    ...changedOnly,
    LOADWISE_CHANGED_ONLY: '',
    GITHUB_EVENT_NAME: 'pull_request',
  });
  assert.equal(defaulted.outputs['exit-code'], '0', defaulted.stderr);
  assert.match(defaulted.stdout, /Findings outside the changed lines are not checked/);
  assert.match(defaulted.stdout, /Gating on changed lines only \(scope: auto\)\. Set `scope: all`/);
  const counted = fixtureRun.run({
    ...changedOnly,
    LOADWISE_COUNT_EXISTING: 'true',
    GITHUB_EVENT_NAME: 'pull_request',
  });
  assert.match(counted.stdout, /\d+ existing findings? outside the changed lines (?:is|are) not shown/);
  const countedOnly = fixtureRun.run({
    ...changedOnly,
    LOADWISE_ANNOTATIONS: 'false',
    LOADWISE_STRICT_COVERAGE: 'false',
    GITHUB_STEP_SUMMARY: '',
    LOADWISE_COUNT_EXISTING: 'true',
    GITHUB_EVENT_NAME: 'pull_request',
  });
  assert.match(countedOnly.stdout, /\d+ existing findings? outside the changed lines (?:is|are) not shown/);
  const everything = fixtureRun.run({
    ...changedOnly,
    LOADWISE_CHANGED_ONLY: '',
    LOADWISE_SCOPE: 'all',
    GITHUB_EVENT_NAME: 'pull_request',
  });
  assert.equal(everything.outputs['exit-code'], '1', everything.stderr);
  assert.doesNotMatch(everything.stdout, /outside the changed lines/);

  const shallow = path.join(fixtureRun.directory, 'shallow checkout');
  git('clone', '-q', '--depth=1', pathToFileURL(fixtureRun.project).href, shallow);
  assert.equal(fixtureGit(shallow, 'rev-parse', '--is-shallow-repository'), 'true');
  fs.writeFileSync(filename, JSON.stringify({ before: base }));
  const push = fixtureRun.run({ ...changedOnly, GITHUB_EVENT_NAME: 'push', LOADWISE_PATH: shallow });
  assert.equal(push.outputs['exit-code'], '1', push.stderr);
  assert.match(push.stderr, /(?:no usable base commit|checkout is shallow).*running a full scan/);

  fs.writeFileSync(filename, JSON.stringify({ pull_request: { base: { sha: base } } }));
  const shallowPullRequest = fixtureRun.run({
    ...changedOnly,
    LOADWISE_CHANGED_ONLY: '',
    GITHUB_EVENT_NAME: 'pull_request',
    LOADWISE_PATH: shallow,
  });
  // The default scope never passes silently: a shallow checkout gates on every finding and says why.
  assert.equal(shallowPullRequest.outputs['exit-code'], '1', shallowPullRequest.stderr);
  assert.match(shallowPullRequest.stderr, /checkout is shallow.*fetch-depth: 0/);

  fs.writeFileSync(filename, JSON.stringify({ before: '0'.repeat(40) }));
  const firstPush = fixtureRun.run({
    ...changedOnly,
    GITHUB_EVENT_NAME: 'push',
    LOADWISE_CHECKERS: 'rel',
    LOADWISE_UPLOAD_SARIF: 'true',
  });
  assert.equal(firstPush.outputs['exit-code'], '0', firstPush.stderr);
  assert.ok(firstPush.outputs['sarif-file']);
});

test('rollback and divergent pushes fall back instead of comparing an earlier common ancestor', (context) => {
  const actionRun = fixture(context);
  const git = (...args: string[]) => fixtureGit(actionRun.project, ...args);
  const apiFile = path.join(actionRun.project, 'openapi.json');
  const api = (paths: object) => JSON.stringify({ openapi: '3.0.0', info: { title: 'Demo', version: '1.0.0' }, paths });
  fs.writeFileSync(apiFile, api({}));
  git('init', '-q');
  git('add', '--', '.');
  git('commit', '-q', '-m', 'base with source');
  const ancestor = git('rev-parse', 'HEAD');
  git('rm', '--', 'slow.ts');
  fs.writeFileSync(apiFile, api({ '/demo': { get: { responses: { '200': { description: 'OK' } } } } }));
  git('add', '--', 'openapi.json');
  git('commit', '-q', '-m', 'previous push removed source');
  const previous = git('rev-parse', 'HEAD');

  const event = path.join(actionRun.directory, 'push.json');
  fs.writeFileSync(event, JSON.stringify({ before: previous }));
  const options = {
    GITHUB_EVENT_NAME: 'push',
    GITHUB_EVENT_PATH: event,
    LOADWISE_CHANGED_ONLY: 'true',
    LOADWISE_UPLOAD_SARIF: 'false',
    LOADWISE_ANNOTATIONS: 'false',
  };
  git('checkout', '--detach', '-q', ancestor);
  const gatedRollback = actionRun.run({ ...options, LOADWISE_CHECKERS: 'rel', LOADWISE_FAIL_ON: 'contract' });
  assert.equal(gatedRollback.outputs['exit-code'], '2', gatedRollback.stderr);
  assert.match(gatedRollback.stderr, /The contract-gated scan is incomplete/);
  assert.match(gatedRollback.stderr, /earlier commit is outside HEAD's history.*running a full scan/);
  assert.match(gatedRollback.stdout, /^Scope: .* \(all files\)/m);

  fs.writeFileSync(path.join(actionRun.project, 'other.ts'), 'export const score = 1;\n');
  git('add', '--', 'other.ts');
  git('commit', '-q', '-m', 'divergent push');
  const divergent = actionRun.run(options);
  assert.equal(divergent.outputs['exit-code'], '1', divergent.stderr);
  assert.match(divergent.stderr, /earlier commit is outside HEAD's history.*running a full scan/);
  assert.match(divergent.stdout, /^Scope: .* \(all files\)/m);

  const override = actionRun.run({ ...options, LOADWISE_BASE_SHA: previous });
  assert.ok(['0', '1'].includes(override.outputs['exit-code']), override.stderr);
  assert.doesNotMatch(override.stderr, /running a full scan/);
  assert.match(override.stdout, new RegExp(`^Scope: .* \\(changed since ${previous}\\)`, 'm'));
});

test('changed-only contract gating reports an incomplete comparison when the base cannot be used', (context) => {
  const actionRun = fixture(context, { showHiddenRules: false });
  const git = (...args: string[]) => fixtureGit(actionRun.project, ...args);
  const apiFile = path.join(actionRun.project, 'openapi.json');
  const api = (paths: object) => JSON.stringify({ openapi: '3.0.0', info: { title: 'Demo', version: '1.0.0' }, paths });
  fs.writeFileSync(apiFile, api({ '/demo': { get: { responses: { '200': { description: 'OK' } } } } }));
  git('init', '-q');
  git('add', '--', '.');
  git('commit', '-q', '-m', 'base');
  const base = git('rev-parse', 'HEAD');
  fs.writeFileSync(apiFile, api({}));
  git('add', '--', '.');
  git('commit', '-q', '-m', 'removed operation');
  const gates = { LOADWISE_CHECKERS: 'reliability', LOADWISE_CHANGED_ONLY: 'true', LOADWISE_FAIL_ON: 'contract' };
  const unavailable = '1'.repeat(40);
  const summary = path.join(actionRun.directory, 'incomplete-summary');
  const incomplete = actionRun.run({ ...gates, GITHUB_STEP_SUMMARY: summary, LOADWISE_BASE_SHA: unavailable });
  assert.deepEqual(incomplete.outputs, { 'exit-code': '2', coverage: 'incomplete' });
  assert.match(incomplete.stderr, /cannot compare API contracts without a usable base commit/i);
  assert.equal(incomplete.scans, 1);
  assert.match(fs.readFileSync(summary, 'utf8'), /\| reliability \| 0 \| 0 \| incomplete \|/);

  const text = { LOADWISE_UPLOAD_SARIF: 'false', LOADWISE_ANNOTATIONS: 'false' };
  const available = actionRun.run({ ...gates, ...text, LOADWISE_BASE_SHA: base });
  assert.equal(available.outputs['exit-code'], '1');
  assert.match(available.stdout, /api-removed-operation/);
  const sourceOnly = actionRun.run({ ...gates, ...text, LOADWISE_CHECKERS: 'perf', LOADWISE_BASE_SHA: unavailable });
  assert.equal(sourceOnly.outputs['exit-code'], '0');
  assert.match(sourceOnly.stderr, /running a full scan/);
  assert.doesNotMatch(sourceOnly.stderr, /cannot compare API contracts/);
});

test('the action installs locked dependencies for its own source in a fresh runner directory', (context) => {
  const temp = tempDirectory(context);
  const runtime = runNode(stage, [], { env: { ...process.env, RUNNER_TEMP: temp } }).stdout.trim();
  assert.equal(path.dirname(runtime), temp);
  assert.deepEqual(
    fs.readFileSync(path.join(runtime, 'package-lock.json')),
    fs.readFileSync(path.join(repository, 'package-lock.json')),
  );
  assert.ok(fs.existsSync(path.join(runtime, 'dist/bin/github-action.js')));
  assert.ok(fs.existsSync(path.join(runtime, 'dist/lib/shared/check-args.js')));
  assert.ok(fs.existsSync(path.join(runtime, 'dist/lib/shared/reporting/action-comparison.js')));
  assert.ok(fs.existsSync(path.join(runtime, 'polyglot/performance/sgconfig.yml')));
  assert.ok(!fs.existsSync(path.join(runtime, 'dist/test')));
  assert.ok(!fs.existsSync(path.join(runtime, 'node_modules')));
  const metadata = fs.readFileSync(action, 'utf8');
  assert.match(metadata, /npm --prefix "\$runtime" ci --omit=dev/);
  assert.match(metadata, /--restore-cache "\$runtime"[^\n]*; then/);
  assert.match(metadata, /sarif_file: \$\{\{ steps\.loadwise\.outputs\.sarif-file \}\}/);
  assert.doesNotMatch(metadata, /npx|hashFiles/);
});

test('the composite exposes outputs and only post-processes a completed uncancelled scan', () => {
  const metadata = fs.readFileSync(action, 'utf8');
  const composite: {
    inputs: Record<string, { default: string }>;
    outputs: Record<string, { value: string }>;
    runs: { steps: { id?: string; env?: Record<string, string> }[] };
  } = parse(metadata);
  const scan = composite.runs.steps.find((step) => step.id === 'loadwise');
  assert.equal(composite.outputs.coverage.value, '${{ steps.loadwise.outputs.coverage }}');
  assert.equal(scan?.env?.LOADWISE_STRICT_COVERAGE, '${{ inputs.strict-coverage }}');
  assert.equal(composite.inputs['strict-coverage'].default, 'false');
  assert.match(metadata, /outputs:\s+exit-code:[\s\S]*?value: \$\{\{ steps\.loadwise\.outputs\.exit-code \}\}/);
  assert.match(metadata, /sarif-file:[\s\S]*?value: \$\{\{ steps\.loadwise\.outputs\.sarif-file \}\}/);
  assert.match(
    metadata,
    /- name: Upload SARIF\n\s+if: .*?!cancelled\(\) && steps\.loadwise\.outcome == 'success' && steps\.loadwise\.outputs\.sarif-file != ''/,
  );
  assert.match(
    metadata,
    /- name: Apply loadwise exit code\n\s+if: .*?!cancelled\(\) && steps\.loadwise\.outcome == 'success' && steps\.loadwise\.outputs\.exit-code != '' && steps\.loadwise\.outputs\.exit-code != '0'/,
  );
  assert.match(metadata, /run: exit "\$LOADWISE_EXIT_CODE"/);

  const workflow = fs.readFileSync(path.join(repository, '.github/workflows/action-smoke.yml'), 'utf8');
  assert.match(workflow, /uses: \.\/\s+continue-on-error: true/);
  assert.match(workflow, /EXIT_CODE: \$\{\{ steps\.loadwise\.outputs\.exit-code \}\}/);
  assert.match(workflow, /SARIF_FILE: \$\{\{ steps\.loadwise\.outputs\.sarif-file \}\}/);
  assert.match(workflow, /upload-sarif: false/);
  assert.doesNotMatch(workflow, /security-events:/);
});

test('the Action counts editor dismissals without failing or annotating them', (context) => {
  const { project, run } = fixture(context);
  fs.writeFileSync(path.join(project, 'tsconfig.json'), '{"compilerOptions":{"jsx":"preserve"},"include":["*.tsx"]}');
  fs.writeFileSync(path.join(project, 'card.tsx'), 'export const Card = () => <img src="logo.png"/>;');
  fs.mkdirSync(path.join(project, '.loadwise'));
  fs.writeFileSync(
    path.join(project, '.loadwise/dismissed.json'),
    '[{"file":"card.tsx","ruleId":"a11y-img-missing-alt"}]',
  );
  const { outputs, stderr, stdout } = run({ LOADWISE_CHECKERS: 'a11y' });
  assert.equal(outputs['exit-code'], '0', stderr);
  assert.match(stderr, /Dismissed 1 finding via \.loadwise\/dismissed\.json/);
  assert.doesNotMatch(stdout, /::warning file=.*card\.tsx/);
  const sarif: SarifReport = JSON.parse(fs.readFileSync(outputs['sarif-file'] ?? '', 'utf8'));
  assert.deepEqual(sarif.runs[0].results, []);
});

test('one report produces SARIF and annotations while preserving a findings exit code', (context) => {
  const { stdout, outputs, scans } = fixture(context).run();
  assert.equal(outputs['exit-code'], '1');
  assert.equal(outputs.coverage, 'complete');
  assert.equal(scans, 1);
  assert.match(stdout, /^::warning file=example app\/slow\.ts,line=\d+,col=\d+,title=/m);
  const sarif: SarifReport = JSON.parse(fs.readFileSync(outputs['sarif-file'] ?? '', 'utf8'));
  assert.equal(sarif.runs.length, 1);
  assert.equal(sarif.runs[0].results.length, stdout.trim().split('\n').length);
  assert.equal(sarif.runs[0].results[0].locations[0].physicalLocation.artifactLocation.uri, 'example%20app/slow.ts');
});

test('the Action uses workspace-relative paths for nested projects without Git metadata', (context) => {
  const { directory, run } = fixture(context, { gitRoot: false });
  const summary = path.join(directory, 'summary');
  const { stdout, outputs } = run({ GITHUB_WORKSPACE: directory, GITHUB_STEP_SUMMARY: summary });
  assert.equal(outputs['exit-code'], '1');
  assert.match(stdout, /^::warning file=example app\/slow\.ts,/m);
  assert.match(fs.readFileSync(summary, 'utf8'), /example app\/slow\.ts:/);
  const sarif: SarifReport = JSON.parse(fs.readFileSync(outputs['sarif-file'] ?? '', 'utf8'));
  assert.equal(sarif.runs[0].automationDetails.id, 'loadwise/performance/example%20app/');
  assert.equal(sarif.runs[0].results[0].locations[0].physicalLocation.artifactLocation.uri, 'example%20app/slow.ts');
});

test('the action respects text-only output and the contract threshold', (context) => {
  const { stdout, outputs, scans } = fixture(context, { showHiddenRules: false }).run({
    LOADWISE_UPLOAD_SARIF: 'false',
    LOADWISE_ANNOTATIONS: 'false',
    LOADWISE_FAIL_ON: 'contract',
  });
  assert.deepEqual(outputs, { 'exit-code': '0', coverage: 'complete' });
  assert.equal(scans, 1);
  assert.match(stdout, /^== Performance ==/m);
  assert.doesNotMatch(stdout, /^::warning/m);
});

test('invalid options report exit code 2 and no SARIF to upload', (context) => {
  const { stderr, outputs } = fixture(context).run({ LOADWISE_CHECKERS: 'unknown' });
  assert.match(stderr, /Unknown --only name/);
  assert.deepEqual(outputs, { 'exit-code': '2', coverage: 'incomplete' });
});

test('the Action validates leading-dash checker and threshold inputs as values', (context) => {
  const actionRun = fixture(context);
  const checker = actionRun.run({ LOADWISE_CHECKERS: '--fix' });
  assert.match(checker.stderr, /Unknown --only name/);
  const threshold = actionRun.run({ LOADWISE_FAIL_ON: '--fix' });
  assert.match(threshold.stderr, /--fail-on must be all or contract/);
});

test('the Action rejects an unknown scope and a scope that contradicts changed-only before scanning', (context) => {
  const cases: [Record<string, string>, RegExp][] = [
    [{ LOADWISE_SCOPE: 'everything' }, /scope must be auto, changed or all/],
    [{ LOADWISE_SCOPE: 'all', LOADWISE_CHANGED_ONLY: 'true' }, /scope: all contradicts changed-only: true/],
    [{ LOADWISE_SCOPE: 'changed', LOADWISE_CHANGED_ONLY: 'false' }, /scope: changed contradicts changed-only: false/],
  ];
  for (const [overrides, message] of cases) {
    const { stderr, outputs, scans } = fixture(context).run(overrides);
    assert.match(stderr, message);
    assert.deepEqual(outputs, { 'exit-code': '2', coverage: 'incomplete' });
    assert.equal(scans, 0);
  }
});

test('the Action rejects mistyped boolean inputs before scanning', (context) => {
  const invalidInputs = {
    'strict-coverage': 'ture',
    'changed-only': 'yes',
    'upload-sarif': 'True',
    annotations: '1',
    'include-contextual': '',
    online: 'FALSE',
  };
  for (const [input, value] of Object.entries(invalidInputs)) {
    const variable = 'LOADWISE_' + input.toUpperCase().replaceAll('-', '_');
    const { stderr, outputs, scans } = fixture(context).run({ [variable]: value });
    assert.ok(stderr.includes(input + ' must be true or false.'), stderr);
    assert.deepEqual(outputs, { 'exit-code': '2', coverage: 'incomplete' });
    assert.equal(scans, 0);
  }
});

test('invalid skip selectors stay on a single diagnostic line', (context) => {
  const { stderr, outputs } = fixture(context).run({
    LOADWISE_CHECKERS: '',
    LOADWISE_SKIP: 'unknown\nchecker\u2028name',
  });
  assert.match(stderr, /Unknown --skip name "unknown\\nchecker name"/);
  assert.equal(stderr.trimEnd().split(/[\r\n\u0085\u2028\u2029]/).length, 1);
  assert.deepEqual(outputs, { 'exit-code': '2', coverage: 'incomplete' });
});

test('the Action logs invalid config errors as one escaped diagnostic', (context) => {
  const { stderr, outputs } = fixture(context).run({
    LOADWISE_CONFIG: 'missing\nconfig\u2028[example].json',
  });
  assert.match(stderr, /^Loadwise: .*missing\\u000aconfig\\u2028\\u005bexample\]\.json/);
  assert.equal(stderr.trimEnd().split(/[\r\n\u0085\u2028\u2029]/).length, 1);
  assert.deepEqual(outputs, { 'exit-code': '2', coverage: 'incomplete' });
});

test('the action accepts a project-relative config containing spaces and keeps one scan', (context) => {
  const actionRun = fixture(context);
  fs.writeFileSync(
    path.join(actionRun.project, 'settings with spaces.json'),
    '{"rules":{"array-repeated-find":"off"}}',
  );
  const { stdout, outputs, scans } = actionRun.run({
    LOADWISE_CONFIG: 'settings with spaces.json',
    LOADWISE_IGNORE: 'array-repeated-membership\nreduce-copy-accumulator',
  });
  assert.doesNotMatch(stdout, /array-repeated-find|array-repeated-membership|reduce-copy-accumulator/);
  assert.ok(outputs['sarif-file']);
  assert.equal(scans, 1);
});

test('the action resolves a relative baseline file containing spaces from the scan directory', (context) => {
  const actionRun = fixture(context);
  const baseline = path.join(actionRun.project, 'known findings.baseline');
  runNode(path.join(repository, 'dist/bin/loadwise.js'), [
    'check',
    '--only',
    'perf',
    `--write-baseline=${baseline}`,
    '--',
    actionRun.project,
  ]);
  const result = actionRun.run({ LOADWISE_BASELINE: 'known findings.baseline' });
  assert.equal(result.outputs['exit-code'], '0');
  assert.doesNotMatch(result.stdout, /^::warning/m);
  assert.equal(result.scans, 1);
});

test('action inputs preserve paths with spaces and repeated workspace scopes', (context) => {
  const actionRun = fixture(context);
  fs.rmSync(path.join(actionRun.project, 'tsconfig.json'));
  fs.rmSync(path.join(actionRun.project, 'slow.ts'));
  fs.writeFileSync(path.join(actionRun.project, 'package.json'), '{"private":true,"workspaces":["packages/*"]}');
  const packages = ['package one', 'package two', 'omitted'];
  for (const [index, name] of packages.entries()) {
    const directory = path.join(actionRun.project, 'packages', name);
    fs.mkdirSync(directory, { recursive: true });
    fs.writeFileSync(path.join(directory, 'package.json'), JSON.stringify({ name: `fixture-${index}` }));
    fs.writeFileSync(path.join(directory, 'tsconfig.json'), '{"include":["*.ts"]}');
    fs.copyFileSync(path.join(repository, 'examples/slow.ts'), path.join(directory, 'slow.ts'));
  }
  const { stdout, outputs, scans } = actionRun.run({
    LOADWISE_WORKSPACES: 'packages/package one\npackages/package two',
  });
  assert.match(stdout, /package one/);
  assert.match(stdout, /package two/);
  assert.doesNotMatch(stdout, /omitted/);
  assert.ok(outputs['sarif-file']);
  assert.equal(scans, 1);
});

test('the job summary counts findings and skipped coverage without a second scan', (context) => {
  const actionRun = fixture(context);
  const summaryFile = path.join(actionRun.project, '../job-summary');
  const { stdout, outputs, scans } = actionRun.run({
    GITHUB_STEP_SUMMARY: summaryFile,
    LOADWISE_CHECKERS: '',
    LOADWISE_SKIP: 'rel,maint,sec',
    LOADWISE_UPLOAD_SARIF: 'false',
    LOADWISE_ANNOTATIONS: 'false',
  });
  assert.equal(outputs['exit-code'], '1');
  assert.equal(outputs['sarif-file'], undefined);
  assert.equal(scans, 1);
  assert.match(stdout, /finding\(s\)/);
  const summary = fs.readFileSync(summaryFile, 'utf8');
  assert.match(summary, /\| performance \| [1-9][0-9]* \| 0 \| complete \|/);
  assert.match(summary, /\| accessibility \| — \| — \| not-applicable \|/);
});

test('the job summary prints maintainability findings that carry an example without annotations or uploads', (context) => {
  const actionRun = fixture(context);
  fs.writeFileSync(path.join(actionRun.project, 'package.json'), '{"name":"example","version":"1.0.0"}');
  fs.writeFileSync(path.join(actionRun.project, 'tsconfig.json'), '{"include":["src"]}');
  fs.mkdirSync(path.join(actionRun.project, 'src'));
  fs.writeFileSync(path.join(actionRun.project, 'src/unused.ts'), 'export const unused = 1;\n');
  const { stdout, outputs, stderr } = actionRun.run({
    GITHUB_STEP_SUMMARY: path.join(actionRun.directory, 'job-summary'),
    LOADWISE_CHECKERS: 'maint',
    LOADWISE_UPLOAD_SARIF: 'false',
    LOADWISE_ANNOTATIONS: 'false',
  });
  assert.deepEqual(outputs, { 'exit-code': '0', coverage: 'complete' }, stderr);
  assert.match(stdout, /unreferenced-file/);
});

test('a SARIF write failure preserves completed scan coverage and reports findings without annotations', (context) => {
  const { outputs, stderr, stdout } = fixture(context).run({ RUNNER_TEMP: '', LOADWISE_ANNOTATIONS: 'false' });
  assert.match(stderr, /RUNNER_TEMP is not set/);
  assert.match(stdout, /slow\.ts/);
  assert.doesNotMatch(stdout, /^::/m);
  assert.deepEqual(outputs, { 'exit-code': '2', coverage: 'complete' });
});

test('a markup report with unchecked scripts is incomplete even when the checker returns zero', (context) => {
  const { directory, run } = fixture(context);
  const project = path.join(directory, 'markup');
  fs.mkdirSync(project);
  fs.writeFileSync(path.join(project, 'index.html'), '<p>Text</p>\n');
  fs.writeFileSync(path.join(project, 'app.js'), 'export const count = 1;\n');
  const options = { LOADWISE_PATH: project };
  const strict = run({ ...options, LOADWISE_STRICT_COVERAGE: 'true' });
  assert.deepEqual(strict.outputs, { 'exit-code': '2', coverage: 'incomplete' });
  assert.match(strict.stderr, /left out 1 JavaScript or TypeScript file/);
  assert.doesNotMatch(strict.stderr, /strict-coverage requires a report/);

  const plain = run({ ...options, LOADWISE_UPLOAD_SARIF: 'false', LOADWISE_ANNOTATIONS: 'false' });
  assert.deepEqual(plain.outputs, { 'exit-code': '0', coverage: 'incomplete' });
  assert.match(plain.stdout, /Some JavaScript or TypeScript files were not checked/);

  const ordinary = run(options);
  assert.equal(ordinary.outputs['exit-code'], '0');
  assert.equal(ordinary.outputs.coverage, 'incomplete');
  assert.ok(ordinary.outputs['sarif-file']);
});

test('strict coverage keeps partial checker diagnostics without claiming a missing report', (context) => {
  const actionRun = fixture(context);
  fs.writeFileSync(path.join(actionRun.project, 'broken.ts'), 'export const broken = ;');
  const { outputs, stdout, stderr } = actionRun.run({ LOADWISE_STRICT_COVERAGE: 'true' });
  assert.match(stdout, /slow\.ts/);
  assert.match(stderr, /broken\.ts/);
  assert.doesNotMatch(stderr, /strict-coverage requires a report/);
  assert.deepEqual(outputs, { 'exit-code': '2', coverage: 'incomplete' });
});

test('without annotations, findings appear in the log only when SARIF is withheld', (context) => {
  const { project, run } = fixture(context);
  const options = { LOADWISE_ANNOTATIONS: 'false' };
  fs.writeFileSync(path.join(project, 'broken.ts'), 'export const broken = ;');
  const partial = run(options);
  assert.deepEqual(partial.outputs, { 'exit-code': '2', coverage: 'incomplete' });
  assert.match(partial.stdout, /slow\.ts/);
  assert.doesNotMatch(partial.stdout, /^::/m);

  fs.writeFileSync(path.join(project, 'broken.ts'), 'export const fixed = 1;');
  const complete = run(options);
  assert.ok(complete.outputs['sarif-file'], complete.stderr);
  assert.equal(complete.stdout, '');
});

test('an unexpected engine exit after printing a report never signals complete coverage or uploads SARIF', (context) => {
  const { run } = fixture(context);
  for (const upload of ['true', 'false']) {
    const { outputs, stderr } = run({
      LOADWISE_TEST_ABNORMAL_EXIT: 'true',
      LOADWISE_ANNOTATIONS: 'false',
      LOADWISE_UPLOAD_SARIF: upload,
    });
    assert.deepEqual(outputs, { 'exit-code': '2', coverage: 'incomplete' });
    assert.match(stderr, /unexpected exit code 3/);
  }
});

test('a checker failure preserves its exit code and withholds incomplete SARIF', (context) => {
  const actionRun = fixture(context);
  fs.writeFileSync(path.join(actionRun.project, 'tsconfig.json'), '{');
  const { outputs } = actionRun.run({ LOADWISE_CHECKERS: 'perf,maint' });
  assert.deepEqual(outputs, { 'exit-code': '2', coverage: 'incomplete' });
});

test('a skipped checker exits successfully without scheduling an empty SARIF upload', (context) => {
  const actionRun = fixture(context);
  const directory = path.join(actionRun.project, 'docs');
  fs.mkdirSync(directory);
  const { outputs } = actionRun.run({ LOADWISE_PATH: directory });
  assert.deepEqual(outputs, { 'exit-code': '0', coverage: 'incomplete' });
  for (const upload of ['true', 'false']) {
    const strict = actionRun.run({
      LOADWISE_PATH: directory,
      LOADWISE_STRICT_COVERAGE: 'true',
      LOADWISE_ANNOTATIONS: 'false',
      LOADWISE_UPLOAD_SARIF: upload,
    });
    assert.deepEqual(strict.outputs, { 'exit-code': '2', coverage: 'incomplete' });
    assert.match(strict.stderr, /strict-coverage requires a report/);
  }
});

test('strict coverage exempts inapplicable checks and preserves a findings threshold', (context) => {
  const { outputs } = fixture(context).run({
    LOADWISE_CHECKERS: 'perf,a11y',
    LOADWISE_STRICT_COVERAGE: 'true',
  });
  assert.equal(outputs.coverage, 'complete');
  assert.equal(outputs['exit-code'], '1');
  assert.ok(outputs['sarif-file']);
});

test('strict coverage withholds partial SARIF when another checker has a usable report', (context) => {
  const actionRun = fixture(context);
  const directory = path.join(actionRun.directory, 'static');
  fs.mkdirSync(directory);
  fs.writeFileSync(path.join(directory, 'page.html'), '<img src="x">');
  const selection = { LOADWISE_PATH: directory, LOADWISE_CHECKERS: 'perf,a11y' };
  const { outputs } = actionRun.run({ ...selection, LOADWISE_STRICT_COVERAGE: 'true' });
  assert.deepEqual(outputs, { 'exit-code': '2', coverage: 'incomplete' });
  const control = actionRun.run(selection);
  assert.equal(control.outputs.coverage, 'incomplete');
  assert.ok(control.outputs['sarif-file'], control.stderr);
  const sarif: SarifReport = JSON.parse(fs.readFileSync(control.outputs['sarif-file'], 'utf8'));
  assert.equal(sarif.runs.length, 1);
  assert.match(sarif.runs[0].automationDetails.id, /^loadwise\/accessibility\//);
  assert.ok(sarif.runs[0].results.length > 0);
});

test('package uploads have stable categories distinct from sibling packages across checkouts', (context) => {
  const first = fixture(context);
  const second = fixture(context);
  fs.cpSync(first.project, path.join(path.dirname(first.project), 'another app'), { recursive: true });
  function categories(run: typeof first, scanPath: string) {
    const { outputs } = run.run({ LOADWISE_PATH: scanPath, LOADWISE_CHECKERS: 'perf,rel' });
    const sarif: SarifReport = JSON.parse(fs.readFileSync(outputs['sarif-file'] ?? '', 'utf8'));
    return sarif.runs.map(({ automationDetails }) => automationDetails.id);
  }
  const expected = ['loadwise/performance/example%20app/', 'loadwise/reliability/example%20app/'];
  assert.deepEqual(categories(first, 'example app'), expected);
  assert.deepEqual(categories(second, './example app'), expected);
  assert.deepEqual(categories(first, 'another app'), [
    'loadwise/performance/another%20app/',
    'loadwise/reliability/another%20app/',
  ]);
});

test('a completed clean scan uploads its empty results', (context) => {
  const actionRun = fixture(context);
  fs.writeFileSync(path.join(actionRun.project, 'slow.ts'), 'export const version = 1;\n');
  const { outputs } = actionRun.run();
  assert.equal(outputs['exit-code'], '0');
  assert.equal(outputs.coverage, 'complete');
  const sarif: SarifReport = JSON.parse(fs.readFileSync(outputs['sarif-file'] ?? '', 'utf8'));
  assert.deepEqual(
    sarif.runs.map(({ results }) => results),
    [[]],
  );
});

test('the action stages and compiles an unbuilt git checkout without devDependencies', (context) => {
  const source = tempDirectory(context);
  const runnerTemp = tempDirectory(context);
  const copySource = (relative: string) => {
    const origin = path.join(repository, relative);
    const destination = path.join(source, relative);
    fs.mkdirSync(path.dirname(destination), { recursive: true });
    fs.cpSync(origin, destination, {
      recursive: true,
      filter: (entry) => !entry.endsWith('.js') && !entry.endsWith('.cjs'),
    });
  };
  for (const entry of [
    'package.json',
    'package-lock.json',
    'PERFORMANCE.md',
    'LICENSE',
    'bin',
    'lib',
    'agent',
    'polyglot',
    'schema',
    'engine/internal/ruledata',
    'examples',
    'scripts/stage-action.ts',
  ]) {
    copySource(entry);
  }
  const runtime = runNode(path.join(source, 'scripts/stage-action.ts'), [], {
    env: { ...process.env, RUNNER_TEMP: runnerTemp },
  }).stdout.trim();
  assert.equal(path.dirname(runtime), runnerTemp);
  assert.ok(!fs.existsSync(path.join(runtime, 'dist/bin/github-action.js')));
  fs.symlinkSync(path.join(repository, 'node_modules'), path.join(runtime, 'node_modules'), 'junction');
  runNode(path.join(source, 'scripts/stage-action.ts'), ['--compile', runtime]);
  const engine = path.join(repository, 'engine/bin', `loadwise-engine${process.platform === 'win32' ? '.exe' : ''}`);
  runNode(path.join(runtime, 'dist/bin/loadwise.js'), ['--help'], {
    env: { ...process.env, LOADWISE_ENGINE_BINARY: process.env.LOADWISE_ENGINE_BINARY ?? engine },
  });
  // The Action renders its reports with this module, which reads the staged rule data as it loads.
  runNode(path.join(runtime, 'dist/lib/shared/formats/index.js'), []);
  assert.ok(fs.existsSync(path.join(runtime, 'dist/bin/github-action.js')));
  assert.ok(fs.existsSync(path.join(runtime, 'dist/lib/shared/check-args.js')));
  assert.ok(fs.existsSync(path.join(runtime, 'dist/lib/shared/reporting/action-comparison.js')));
});

for (const build of ['prebuilt', 'source']) {
  test(`the Action stages only ${build} runtime files`, (context) => {
    const source = tempDirectory(context);
    const runnerTemp = tempDirectory(context);
    const prefix = build === 'prebuilt' ? 'dist/' : '';
    const extension = build === 'prebuilt' ? 'js' : 'ts';
    const expected = [
      'package.json',
      'engine/internal/ruledata/policy.json',
      'package-lock.json',
      'polyglot/security/sgconfig.yml',
      'schema/loadwise.config.schema.json',
      `${prefix}bin/github-action.${extension}`,
      `${prefix}lib/shared/check-args.${extension}`,
      `engine/bin/loadwise-engine${process.platform === 'win32' ? '.exe' : ''}`,
    ];
    const omitted = [
      `${prefix}lib/shared/check-args.${extension}.map`,
      'examples/slow.ts',
      'docs/assets/cli-workflow.gif',
      'agent/hooks/check-edited-file.mjs',
      'PERFORMANCE.md',
      'scripts/setup-dev-hooks.mjs',
    ];
    for (const file of [...expected, ...omitted]) {
      const target = path.join(source, file);
      fs.mkdirSync(path.dirname(target), { recursive: true });
      fs.writeFileSync(
        target,
        file === 'package.json' ? '{"type":"module","files":["examples","dist/lib","!dist/**/*.map"]}' : '',
      );
    }
    const script = path.join(source, 'scripts/stage-action.ts');
    fs.mkdirSync(path.dirname(script), { recursive: true });
    fs.copyFileSync(path.join(repository, 'scripts/stage-action.ts'), script);
    const runtime = runNode(script, [], { env: { ...process.env, RUNNER_TEMP: runnerTemp } }).stdout.trim();
    for (const file of expected) assert.ok(fs.existsSync(path.join(runtime, file)), file);
    for (const file of omitted) assert.equal(fs.existsSync(path.join(runtime, file)), false, file);
  });
}

test('runtime cleanup only removes a staged directory and leaves SARIF available for upload', (context) => {
  const runnerTemp = tempDirectory(context);
  const outside = tempDirectory(context);
  const runtime = fs.mkdtempSync(path.join(runnerTemp, 'loadwise-runtime-'));
  const outsideRuntime = fs.mkdtempSync(path.join(outside, 'loadwise-runtime-'));
  const reportDirectory = fs.mkdtempSync(path.join(runnerTemp, 'loadwise-report-'));
  const report = path.join(reportDirectory, 'loadwise.sarif');
  fs.writeFileSync(report, '{}');
  const sourceStage = path.join(repository, 'scripts/stage-action.ts');
  const env = { ...process.env, RUNNER_TEMP: runnerTemp };
  for (const target of [outsideRuntime, reportDirectory]) {
    const refused = spawnSync(process.execPath, [sourceStage, '--cleanup', target], { env, encoding: 'utf8' });
    assert.notEqual(refused.status, 0);
    assert.match(refused.stderr, /Expected a staged runtime directory/);
    assert.ok(fs.existsSync(target));
  }
  runNode(sourceStage, ['--cleanup', runtime], { env });
  assert.ok(!fs.existsSync(runtime));
  assert.equal(fs.readFileSync(report, 'utf8'), '{}');
  const metadata = fs.readFileSync(action, 'utf8');
  assert.match(metadata, /trap '.*--cleanup "\$runtime".*' EXIT/);
  assert.match(metadata, /Loadwise runtime setup took [^\n]+\n\s*scan_started=\$SECONDS/);
  const cacheCleanup = metadata.indexOf('--cleanup-cache');
  assert.ok(cacheCleanup > metadata.indexOf('actions/cache/save@'));
  assert.ok(cacheCleanup < metadata.indexOf('upload-sarif@'));
});

test('cache preparation refuses extra output lines in runner metadata', (context) => {
  const script = cacheFixtureScript(context);
  const env = { ...process.env, RUNNER_TEMP: tempDirectory(context), RUNNER_OS: 'Linux\nsave=true' };
  const result = spawnSync(process.execPath, [script, '--prepare-cache'], { env, encoding: 'utf8' });
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /single-line values/);
  assert.equal(result.stdout, '');
});

function cacheFixtureScript(context: TestContext): string {
  const source = tempDirectory(context);
  fs.writeFileSync(path.join(source, 'package.json'), '{"type":"module"}');
  const script = path.join(source, 'scripts/stage-action.ts');
  fs.mkdirSync(path.dirname(script));
  fs.copyFileSync(path.join(repository, 'scripts/stage-action.ts'), script);
  return script;
}

test('runtime fingerprints stream complete files including a short last chunk and empty files', (context) => {
  const script = cacheFixtureScript(context);
  const runnerTemp = tempDirectory(context);
  const env = { ...process.env, RUNNER_TEMP: runnerTemp };
  const runtime = tempDirectory(context);
  const asset = 'node_modules/engine.bin';
  const empty = 'dist/empty.js';
  const bytes = Buffer.alloc(512 * 1024 + 1, 0xab);
  bytes[bytes.length - 1] = 0xcd;
  fs.mkdirSync(path.join(runtime, 'node_modules'));
  fs.mkdirSync(path.join(runtime, 'dist'));
  fs.writeFileSync(path.join(runtime, asset), bytes);
  fs.writeFileSync(path.join(runtime, empty), '');

  const preload = path.join(runnerTemp, 'no-whole-engine.cjs');
  fs.writeFileSync(
    preload,
    `const fs = require('node:fs');
     const read = fs.readFileSync;
     fs.readFileSync = (file, ...options) => {
       if (String(file).endsWith('engine.bin')) throw new Error('read the whole binary');
       return read(file, ...options);
     };`,
  );
  runNode('--require', [preload, script, '--store-cache', runtime, 'key'], { env });
  const cache = path.join(runnerTemp, 'loadwise-runtime-cache');
  const manifest = JSON.parse(fs.readFileSync(path.join(cache, 'loadwise-runtime-manifest.json'), 'utf8'));
  assert.equal(manifest.files[asset], createHash('sha256').update(bytes).digest('hex'));
  assert.equal(manifest.files[empty], createHash('sha256').digest('hex'));

  bytes[bytes.length - 1] = 0;
  fs.writeFileSync(path.join(cache, asset), bytes);
  const restore = spawnSync(process.execPath, [script, '--restore-cache', tempDirectory(context), 'key'], {
    env,
    encoding: 'utf8',
  });
  assert.equal(restore.status, 1, restore.stderr);
  assert.match(restore.stdout, /did not match its manifest/);
});

test('the cache key includes the staging script itself', (context) => {
  const script = cacheFixtureScript(context);
  const env = { ...process.env, RUNNER_TEMP: tempDirectory(context) };
  const prepare = () => runNode(script, ['--prepare-cache'], { env }).stdout;
  const original = prepare();
  assert.equal(prepare(), original);
  fs.appendFileSync(script, '\n// updated staging logic\n');
  assert.notEqual(prepare(), original);
});

test('a runtime cached with an external engine cannot replace one that needs the published package', (context) => {
  const script = cacheFixtureScript(context);
  const env = { ...process.env, RUNNER_TEMP: tempDirectory(context) };
  const prepare = (binary: string) =>
    runNode(script, ['--prepare-cache'], { env: { ...env, LOADWISE_ENGINE_BINARY: binary } }).stdout;
  const external = prepare('first-engine');
  assert.equal(prepare('second-engine'), external);
  assert.notEqual(prepare(''), external);
});

test('a failed cache restore leaves an unbuilt runtime ready for cold setup', (context) => {
  const script = cacheFixtureScript(context);
  const runnerTemp = tempDirectory(context);
  const env = { ...process.env, RUNNER_TEMP: runnerTemp };
  const cache = path.join(runnerTemp, 'loadwise-runtime-cache');
  const runtime = tempDirectory(context);
  const restore = () =>
    spawnSync(process.execPath, [script, '--restore-cache', runtime, 'key'], { env, encoding: 'utf8' });
  fs.mkdirSync(cache);
  fs.writeFileSync(path.join(cache, 'loadwise-runtime-manifest.json'), JSON.stringify({ key: 'key' }));
  const malformed = restore();
  assert.equal(malformed.status, 1);
  assert.match(malformed.stdout, /No cached Loadwise runtime was restored/);

  const cold = tempDirectory(context);
  for (const entry of ['node_modules', 'dist']) {
    fs.mkdirSync(path.join(cold, entry));
    fs.writeFileSync(path.join(cold, entry, 'index.js'), '');
  }
  runNode(script, ['--store-cache', cold, 'key'], { env });
  fs.writeFileSync(path.join(runtime, 'dist'), 'occupied');
  const conflict = restore();
  assert.equal(conflict.status, 1);
  assert.match(conflict.stdout, /Could not restore the cached Loadwise runtime/);
  assert.deepEqual(fs.readdirSync(runtime), ['dist']);
  assert.ok(fs.existsSync(path.join(cache, 'node_modules/index.js')));

  const preload = path.join(runnerTemp, 'block-rollback.cjs');
  fs.writeFileSync(
    preload,
    `
    const fs = require('node:fs');
    const rename = fs.renameSync;
    fs.renameSync = (from, to) => {
      if (from === process.env.BLOCKED_SOURCE) throw new Error('busy');
      return rename(from, to);
    };
  `,
  );
  const blocked = spawnSync(process.execPath, ['--require', preload, script, '--restore-cache', runtime, 'key'], {
    env: { ...env, BLOCKED_SOURCE: path.join(runtime, 'node_modules') },
    encoding: 'utf8',
  });
  assert.equal(blocked.status, 1);
  assert.match(blocked.stdout, /Could not restore the cached Loadwise runtime/);
  assert.deepEqual(fs.readdirSync(runtime), ['dist']);
});

test('the runtime cache restores only a verified build for the same key', (context) => {
  const runnerTemp = tempDirectory(context);
  const env = { ...process.env, RUNNER_TEMP: runnerTemp, GITHUB_EVENT_NAME: 'push' };
  const outputs = (extra: Record<string, string> = {}): Record<string, string> =>
    Object.fromEntries(
      runNode(stage, ['--prepare-cache'], { env: { ...env, ...extra } })
        .stdout.trim()
        .split('\n')
        .map((line) => line.split(/=(.*)/s).slice(0, 2)),
    );
  const { key = '', directory = '', save } = outputs();
  assert.equal(directory, path.join(fs.realpathSync.native(runnerTemp), 'loadwise-runtime-cache'));
  assert.equal(save, 'true');
  assert.match(key, new RegExp(`-node${process.versions.node}-[0-9a-f]{64}$`));
  assert.equal(outputs().key, key);

  const coldRuntime = runNode(stage, [], { env }).stdout.trim();
  const dependency = path.join('node_modules', 'example', 'index.js');
  fs.mkdirSync(path.dirname(path.join(coldRuntime, dependency)), { recursive: true });
  fs.writeFileSync(path.join(coldRuntime, dependency), 'export {};\n');
  const restore = (runtime: string, cacheKey: string) =>
    spawnSync(process.execPath, [stage, '--restore-cache', runtime, cacheKey], { env, encoding: 'utf8' }).status;

  const missRuntime = runNode(stage, [], { env }).stdout.trim();
  assert.equal(restore(missRuntime, key), 1);
  runNode(stage, ['--store-cache', coldRuntime, key], { env });
  assert.equal(restore(missRuntime, `${key}-other`), 1);
  fs.appendFileSync(path.join(directory, dependency), '// tampered\n');
  assert.equal(restore(missRuntime, key), 1);
  assert.ok(!fs.existsSync(path.join(missRuntime, 'node_modules')));

  runNode(stage, ['--store-cache', coldRuntime, key], { env });
  const warmRuntime = runNode(stage, [], { env }).stdout.trim();
  assert.equal(restore(warmRuntime, key), 0);
  assert.equal(fs.readFileSync(path.join(warmRuntime, dependency), 'utf8'), 'export {};\n');

  runNode(stage, ['--cleanup-cache'], { env });
  assert.ok(!fs.existsSync(directory));
  const pullRequest = { GITHUB_EVENT_NAME: 'pull_request', GITHUB_REPOSITORY: 'owner/repo' };
  assert.equal(outputs({ ...pullRequest, LOADWISE_PR_HEAD_REPOSITORY: 'fork/repo' }).save, 'false');
  assert.equal(outputs({ ...pullRequest, LOADWISE_PR_HEAD_REPOSITORY: 'owner/repo' }).save, 'true');
});
