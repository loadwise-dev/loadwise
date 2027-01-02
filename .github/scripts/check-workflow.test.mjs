import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';
import { parse } from 'yaml';
import { workflowTestBash } from './workflow-test-bash.mjs';

function workflow(name) {
  return parse(fs.readFileSync(new URL(`../workflows/${name}.yml`, import.meta.url), 'utf8'));
}

const check = workflow('check');
const editor = workflow('editor-package');
const release = workflow('release');
const manifest = JSON.parse(fs.readFileSync(new URL('../../package.json', import.meta.url), 'utf8'));

test('CI reports every unexpected job result and permits expected skips', () => {
  const gate = check.jobs.passed;
  const script = gate.steps.find(({ name }) => name === 'Verify required job results').run;
  const source = script.match(/node <<'NODE'\n([\s\S]+)\nNODE/)[1];
  const results = Object.fromEntries(gate.needs.map((job) => [job, { result: 'success' }]));
  results['docs-tests'].result = 'skipped';
  results['engine-other'].result = 'skipped';
  results['check-compat'].result = 'skipped';
  results['check-serial'].result = 'skipped';
  results['detection-bench'].result = 'skipped';
  results['windows-smoke'].result = 'skipped';
  const verify = () =>
    spawnSync(process.execPath, ['-e', source], {
      encoding: 'utf8',
      env: { ...process.env, RESULTS: JSON.stringify(results) },
    });
  results.scope.outputs = { 'full-matrix': 'false', 'engine-targets': '[]', 'compat-matrix': '[]' };
  const passing = verify();
  assert.equal(passing.status, 0, passing.stderr);
  Object.assign(results.scope.outputs, { 'full-matrix': 'true', 'package-smoke': 'true' });
  assert.match(verify().stderr, /::error::windows-smoke: expected success, received skipped/);
  results['windows-smoke'].result = 'success';
  results.macos.result = 'cancelled';
  results['editor-package'].result = 'cancelled';
  results.check.result = 'failure';
  const failed = verify();
  assert.equal(failed.status, 1);
  assert.match(failed.stderr, /::error::macos: expected success, received cancelled/);
  assert.match(failed.stderr, /::error::editor-package: expected success, received cancelled/);
  assert.match(failed.stderr, /::error::check: expected success, received failure/);
  assert.match(failed.stderr, /runner availability/);
});

const npmInstall = /^\s*npm\s+(?:--prefix(?:=|\s+)\S+\s+)?(?:ci|clean-install|install|i)(?=\s|$)/;
// The workflows use simple commands and shell lists. Inspect each install with its own flags.
function installCommands(steps = []) {
  return steps
    .flatMap(({ run }) => (run ?? '').split(/[\n;&|]+/))
    .map((command) => command.trim())
    .filter((command) => npmInstall.test(command));
}

test('a chained install cannot borrow the flags of another command', () => {
  const run = 'echo setup && npm ci || npm install --ignore-scripts; npm --prefix tools i | cat';
  assert.deepEqual(installCommands([{ run }]), ['npm ci', 'npm install --ignore-scripts', 'npm --prefix tools i']);
});

test('CI installs skip lifecycle scripts and retain optional binaries for ast-grep checks', () => {
  for (const definition of [check, workflow('coverage'), release, workflow('stress')]) {
    let installs = 0;
    for (const [name, job] of Object.entries(definition.jobs)) {
      const commands = installCommands(job.steps);
      installs += commands.length;
      for (const command of commands) {
        assert.match(command, /\s--ignore-scripts(?:\s|$)/, `${definition.name} / ${name}`);
        if (job.env?.LOADWISE_REQUIRE_AST_GREP === '1') assert.doesNotMatch(command, /--omit=optional/);
      }
    }
    assert.ok(installs > 0, `No npm install commands found in ${definition.name}`);
  }
});

test('the published Action installs its runtime without lifecycle scripts', () => {
  const action = parse(fs.readFileSync(new URL('../../action.yml', import.meta.url), 'utf8'));
  const commands = installCommands(action.runs.steps);
  assert.ok(commands.length > 0);
  for (const command of commands) assert.match(command, /\s--ignore-scripts(?:\s|$)/);
});

test('security scans retain read access to check out a private repository', () => {
  for (const job of [workflow('codeql').jobs.analyze, workflow('scorecard').jobs.analysis]) {
    assert.equal(job.permissions.contents, 'read');
    assert.equal(job.permissions['security-events'], 'write');
  }
});

test('manual signing requires the default branch and release environment', () => {
  const sign = workflow('sign-published-release').jobs.sign;
  assert.equal(sign.if, "github.ref == format('refs/heads/{0}', github.event.repository.default_branch)");
  assert.equal(sign.environment, 'release');
});

test('signing and resumption accept the same release tag pattern', () => {
  const sign = workflow('sign-published-release').jobs.sign.steps;
  const validate = sign.find((step) => step.name === 'Validate the release tag');
  const verify = release.jobs['resume-verification'].steps.find((step) => step.id === 'source');
  const pattern = verify.run.match(/=~ (\S+)/)[1];
  assert.ok(validate.run.includes(`=~ ${pattern} `));
  assert.match(sign.at(-1).run, /jq -r --arg name "\$bundle_name"/);
});

test('every job that runs tests or benchmarks has the engine binary first', () => {
  const runsTheEngine = /dist\/scripts\/run-tests\.js|npm run bench:/;
  const providesTheEngine = /^\.\/\.github\/actions\/(build-)?scan-engine$/;
  for (const definition of [check, workflow('coverage'), release, workflow('stress')]) {
    for (const [name, job] of Object.entries(definition.jobs)) {
      const steps = job.steps ?? [];
      const firstTest = steps.findIndex((step) => runsTheEngine.test(step.run ?? ''));
      if (firstTest === -1) continue;
      const engine = steps.findIndex((step) => providesTheEngine.test(step.uses ?? ''));
      assert.ok(engine !== -1 && engine < firstTest, `${definition.name} / ${name}`);
    }
  }
});

test('a release compiles the engine from its checkout without restoring a cache', () => {
  const engineSteps = (definition) =>
    Object.values(definition.jobs)
      .flatMap(({ steps }) => steps ?? [])
      .filter(({ uses }) => uses === './.github/actions/build-scan-engine');
  assert.deepEqual(
    engineSteps(release).map((step) => step.with?.cache),
    [false],
  );
  // release.yml calls this workflow from a tag push, so only pull request runs may start from a cached engine.
  const goEngine = workflow('go-engine');
  assert.deepEqual(
    engineSteps(goEngine).map((step) => step.with.cache),
    ["${{ github.event_name == 'pull_request' }}"],
  );
  const rebuild = goEngine.jobs.build.steps.find(({ name }) => name === 'Rebuild from an empty cache and compare');
  assert.match(rebuild.env.GOCACHE, /gocache-second$/);
  assert.match(rebuild.run, /build\.mjs --require --target/);
  const editorGo = editor.jobs.engine.steps.find(({ uses }) => uses?.startsWith('actions/setup-go@'));
  assert.equal(editorGo.with.cache, false);
});

test('Go compilation caches can reuse packages when the module or compiler changes', () => {
  for (const name of ['prepare-go-tests', 'build-scan-engine']) {
    const action = parse(fs.readFileSync(new URL(`../actions/${name}/action.yml`, import.meta.url), 'utf8'));
    const restore = action.runs.steps.find(({ id }) => id === 'packages').with;
    assert.match(restore.key, /'engine\/go\.mod'/);
    assert.match(restore.key, /'scripts\/go-engine\/compiler-module\.mjs'/);
    assert.equal(restore['restore-keys'], restore.key.slice(0, restore.key.indexOf('${{ hashFiles')));
  }
});

test('the race detector exercises the shared checker and replay packages', () => {
  const race = workflow('go-engine-platforms').jobs.race;
  const packages = race.strategy.matrix.include.flatMap((shard) => shard.packages.split(' '));
  for (const folder of ['engine', 'rule', 'analyzers/...', 'checkrun', 'replay', 'shared/taintpath'])
    assert.ok(packages.includes(`internal/${folder}`), folder);
});

test('the race detector selects concurrent cache tests in each additional package', () => {
  const race = workflow('go-engine-platforms').jobs.race;
  const caches = race.steps.find(({ name }) => name === 'Race-test concurrent cache access');
  assert.equal(caches.env.RACE, 'true');
  assert.equal(caches.env.CGO_ENABLED, '1');
  const pattern = new RegExp(caches.run.match(/-run='([^']+)'/)[1]);
  for (const folder of caches.env.PACKAGES.split(' ')) {
    const directory = new URL(`../../engine/${folder}/`, import.meta.url);
    const tests = fs.readdirSync(directory).filter((file) => file.endsWith('_test.go'));
    const selected = tests.some((file) => {
      const source = fs.readFileSync(new URL(file, directory), 'utf8');
      return [...source.matchAll(/^func (Test\w+)\(/gm)].some(([, name]) => pattern.test(name));
    });
    assert.ok(selected, `No race tests selected in ${folder}`);
  }
});

test('the Go test shards of each system leave no package out', () => {
  for (const name of ['go-engine', 'go-engine-platforms']) {
    const matrix = workflow(name).jobs.test.strategy.matrix.include;
    const include = Array.isArray(matrix) ? matrix : evaluate(matrix, { github: { event_name: 'push' } });
    for (const os of new Set(include.map((shard) => shard.os))) {
      const shards = include.filter((shard) => shard.os === os);
      const rest = shards.filter((shard) => shard.except);
      assert.equal(rest.length, 1, `${name} ${os}`);
      const named = shards.flatMap((shard) => shard.packages?.split(' ') ?? []);
      assert.deepEqual(rest[0].except.split(' ').sort(), named.sort(), `${name} ${os}`);
      for (const folder of named) assert.ok(fs.existsSync(new URL(`../../engine/${folder}`, import.meta.url)), folder);
    }
  }
});

test('every workflow and action uses the same Go toolchain', () => {
  let installs = 0;
  for (const folder of ['workflows', 'actions']) {
    const directory = fileURLToPath(new URL(`../${folder}/`, import.meta.url));
    for (const file of fs.readdirSync(directory, { recursive: true }).filter((name) => name.endsWith('.yml'))) {
      const text = fs.readFileSync(path.join(directory, file), 'utf8');
      assert.doesNotMatch(text, /GO_VERSION|go-version: /, file);
      const setups = text.match(/uses: actions\/setup-go@/g)?.length ?? 0;
      assert.equal(text.match(/go-version-file: \.go-version$/gm)?.length ?? 0, setups, file);
      installs += setups;
    }
  }
  assert.ok(installs > 1);
  const read = (file) => fs.readFileSync(new URL(`../../${file}`, import.meta.url), 'utf8');
  const toolchain = read('.go-version').trim();
  assert.match(toolchain, /^\d+\.\d+\.\d+$/);
  // GOTOOLCHAIN=local fails a build whose go.mod asks for a newer Go.
  const required = read('engine/go.mod').match(/^go ([\d.]+)$/m)[1];
  assert.ok(toolchain.localeCompare(required, 'en', { numeric: true }) >= 0, `${toolchain} < ${required}`);
});

test('the Action smoke workflow watches each direct local import of the entrypoint', () => {
  const paths = workflow('action-smoke').on.pull_request.paths;
  const entry = fs.readFileSync(new URL('../../bin/github-action.ts', import.meta.url), 'utf8');
  for (const { fileName } of ts.preProcessFile(entry).importedFiles) {
    if (!fileName.startsWith('../')) continue;
    const source = fileName.slice('../'.length).replace(/\.js$/, '.ts');
    assert.ok(
      paths.some((pattern) => path.posix.matchesGlob(source, pattern)),
      fileName,
    );
  }
});

test('only jobs that compare the parent commit fetch extra history', () => {
  for (const [name, job] of Object.entries(check.jobs)) {
    const checkout = job.steps?.find((step) => step.uses?.startsWith('actions/checkout@'));
    if (!checkout) continue;
    const needsParent = job.steps.some((step) => step.run?.includes('HEAD^1'));
    assert.equal(checkout.with?.['fetch-depth'] ?? 1, needsParent ? 2 : 1, name);
  }
});

test('the shared TypeScript build covers every editor entry with the same compiler options', () => {
  function readConfig(name) {
    const file = fileURLToPath(new URL('../../' + name, import.meta.url));
    const config = ts.getParsedCommandLineOfConfigFile(
      file,
      {},
      {
        ...ts.sys,
        onUnRecoverableConfigFileDiagnostic: (diagnostic) => assert.fail(String(diagnostic.messageText)),
      },
    );
    assert.deepEqual(config.errors, []);
    const options = { ...config.options };
    delete options.configFilePath;
    delete options.tsBuildInfoFile;
    return { options, files: new Set(config.fileNames) };
  }
  const build = readConfig('tsconfig.json');
  const packaging = readConfig('editor/tsconfig.package.json');
  assert.deepEqual(packaging.options, build.options);
  for (const source of packaging.files) assert.ok(build.files.has(source), source);
});

test('check packages each editor target from the build artifact of the same run', () => {
  const job = check.jobs['editor-package'];
  const upload = check.jobs.build.steps.find((step) => step.uses?.startsWith('actions/upload-artifact@'));
  assert.ok(job.needs.includes('build'));
  assert.equal(job.with['dist-artifact'], upload.with.name);
  assert.ok(check.jobs.passed.needs.includes('editor-package'));
  const { steps } = editor.jobs.vsix;
  const download = steps.find((step) => step.uses?.startsWith('actions/download-artifact@'));
  assert.deepEqual(download.with, { name: '${{ inputs.dist-artifact }}', path: upload.with.path });
  assert.equal(download.if, "inputs.dist-artifact != ''");
  const pack = steps.find((step) => step.run === 'npm run editor:package:compiled');
  assert.equal(pack.if, download.if);
  assert.equal(manifest.scripts['editor:package:compiled'], 'node editor/package-vsix.mjs');
  const smoke = steps.find((step) => step.run?.includes('node .github/scripts/smoke-editor-package.mjs'));
  assert.ok(steps.indexOf(download) < steps.indexOf(pack) && steps.indexOf(pack) < steps.indexOf(smoke));
  assert.equal(smoke.if, undefined);
  assert.equal(smoke['continue-on-error'], undefined);
});

test('release builds the editor from its checkout and every target still tests the editor client', () => {
  assert.equal(release.jobs['editor-package'].with?.['dist-artifact'], undefined);
  assert.equal(editor.on.workflow_call.inputs['dist-artifact'].default, '');
  const { steps } = editor.jobs.vsix;
  const install = steps.find((step) => step.run?.startsWith('npm ci ') && !step.run.includes('--prefix editor'));
  const pack = steps.find((step) => step.run === 'npm run editor:package');
  assert.equal(install.if, "inputs.dist-artifact == ''");
  assert.equal(pack.if, install.if);
  assert.match(manifest.scripts['editor:package'], /^tsc -p editor\/tsconfig\.package\.json && /);
  const client = steps.find((step) => step.run === 'npm test --prefix editor');
  assert.equal(client.if, undefined);
  assert.ok(steps.indexOf(install) < steps.indexOf(client) && steps.indexOf(client) < steps.indexOf(pack));
});

/** Evaluates the parts of the GitHub expression language these workflows use. */
function evaluate(expression, { github = {}, inputs = {}, needs = {} }) {
  const source = String(expression)
    .replaceAll(/^\$\{\{|\}\}$/g, '')
    .replaceAll(/\bneeds\.([\w-]+)\.outputs\.([\w-]+)/g, "needs['$1'].outputs['$2']")
    .replaceAll(/\bneeds\.([\w-]+)\.result\b/g, "needs['$1'].result")
    .replaceAll(/\binputs\.([\w-]+)/g, "inputs['$1']")
    .replaceAll('!cancelled()', 'true')
    .replaceAll('always()', 'true');
  const format = (text, ...values) => text.replaceAll(/\{(\d)\}/g, (match, index) => values[index]);
  const names = ['github', 'inputs', 'needs', 'format', 'fromJSON'];
  return new Function(...names, `return (${source});`)(github, inputs, needs, format, JSON.parse);
}

const bash = workflowTestBash();
const scopeStep = check.jobs.scope.steps.find(({ id }) => id === 'scope');

// Answers for the three GitHub reads of the scope step; an empty answer reads as "no queue delay, no earlier run".
const ghStub = 'gh() { case "$*" in */jobs*) echo "$STUB_QUEUE" ;; */labels*) echo "$STUB_FULL_CI" ;; esac; }';

function temporaryRepository(context, files) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-check-scope-'));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const git = (...args) => {
    const identity = ['-c', 'user.name=ci', '-c', 'user.email=ci@example.invalid', '-c', 'commit.gpgsign=false'];
    const result = spawnSync('git', [...identity, ...args], { cwd: directory, encoding: 'utf8' });
    assert.equal(result.status, 0, result.stderr);
    return result.stdout.trim();
  };
  const write = (file, contents) => {
    fs.mkdirSync(path.dirname(path.join(directory, file)), { recursive: true });
    fs.writeFileSync(path.join(directory, file), contents);
  };
  git('init', '-q');
  for (const file of files) write(file, 'before\n');
  git('add', '.');
  git('commit', '-qm', 'base');
  const base = git('rev-parse', 'HEAD');
  /** Puts HEAD one commit after the base, changing exactly `changed`. */
  const change = (changed) => {
    git('checkout', '-q', '--detach', base);
    for (const file of changed) write(file, 'after\n');
    git('add', '.');
    git('commit', '-qm', 'change');
  };
  const run = (script, env = {}) => {
    const output = path.join(directory, '.git', 'output');
    fs.writeFileSync(output, '');
    // A file, not -c: Git Bash on Windows mangles the quotes of a long argument.
    fs.writeFileSync(path.join(directory, '.git', 'step.sh'), `${ghStub}\n${script}`);
    const result = spawnSync(bash, ['--noprofile', '--norc', '-e', '-o', 'pipefail', '.git/step.sh'], {
      cwd: directory,
      env: { ...process.env, GITHUB_OUTPUT: output, ...env },
      encoding: 'utf8',
    });
    assert.equal(result.status, 0, result.stderr || result.stdout);
    return Object.fromEntries(
      fs
        .readFileSync(output, 'utf8')
        .split('\n')
        .filter(Boolean)
        .map((line) => [line.slice(0, line.indexOf('=')), line.slice(line.indexOf('=') + 1)]),
    );
  };
  return { base, change, run };
}

/** Which jobs of check.yml start for the scope outputs, following each job's `if` as GitHub does. */
function startedJobs(outputs, github) {
  const results = { scope: { result: 'success', outputs } };
  const ancestorsSucceeded = (name) =>
    [check.jobs[name].needs ?? []]
      .flat()
      .every((need) => results[need].result === 'success' && ancestorsSucceeded(need));
  const settle = (name) => {
    if (results[name]) return;
    const job = check.jobs[name];
    const needs = [job.needs ?? []].flat();
    needs.forEach(settle);
    const condition = job.if ?? 'true';
    const statusChecked = /\b(cancelled|always|failure|success)\(\)/.test(condition);
    const runs = (statusChecked || ancestorsSucceeded(name)) && evaluate(condition, { github, needs: results });
    results[name] = { result: runs ? 'success' : 'skipped' };
  };
  check.jobs.passed.needs.forEach(settle);
  return results;
}

function vsixTargets(outputs, github) {
  const caller = check.jobs['editor-package'].with;
  const needs = { scope: { outputs } };
  const inputs = {
    macos: evaluate(caller.macos, { github, needs }),
    arm64: evaluate(caller.arm64, { github, needs }),
  };
  return evaluate(editor.jobs.vsix.strategy.matrix.include, { github, inputs }).map(({ target }) => target);
}

function matchesPaths(paths, source) {
  let included = false;
  for (const pattern of paths) {
    const excluded = pattern.startsWith('!');
    if (path.posix.matchesGlob(source, excluded ? pattern.slice(1) : pattern)) included = !excluded;
  }
  return included;
}

test('release metadata alone skips CPU and platform runs', () => {
  const pins = 'engine/release-pins.json';
  for (const name of ['go-engine-cpu', 'go-engine-platforms']) {
    const { push, pull_request: pullRequest } = workflow(name).on;
    assert.equal(matchesPaths(push.paths, pins), false);
    assert.equal(matchesPaths(push.paths, 'engine/go.mod'), true);
    assert.equal(matchesPaths(pullRequest.paths, pins), false);
  }
});

function pullRequestWorkflows(changed) {
  const triggered = [];
  const directory = fileURLToPath(new URL('../workflows/', import.meta.url));
  for (const file of fs.readdirSync(directory)) {
    const name = file.replace('.yml', '');
    const on = workflow(name).on;
    if (name === 'check' || !on || !Object.hasOwn(on, 'pull_request')) continue;
    const paths = on.pull_request?.paths;
    if (!paths || changed.some((source) => matchesPaths(paths, source))) triggered.push(name);
  }
  return triggered.sort();
}

const linuxJobs = ['scope', 'build', 'engine', 'lint', 'check', 'node-minimum'];
const engineRule = 'engine/internal/rules/perf/nplusone/rule.go';
const engineTest = 'engine/internal/rules/perf/nplusone/rule_test.go';
const engineReplay = 'engine/internal/engine/testdata/replay/perf.jsonl.gz';
const windowsGoFile = 'engine/internal/shared/system/git_windows.go';
const engineWorkflows = ['codeql', 'go-engine', 'go-engine-cpu'];
const everyTarget = ['darwin-arm64', 'darwin-x64', 'linux-arm64', 'linux-x64', 'win32-arm64', 'win32-x64'];
const capacityScript = '.github/scripts/ci-capacity-retry.mjs';
const capacityTest = '.github/scripts/ci-capacity-retry.test.mjs';

// `jobs` are check.yml's besides `CI passed`; `engines` the targets built; `windows` and `node22` their shard counts.
const cases = [
  {
    title: 'a three-minute queue still runs parallel Linux shards',
    changed: [engineRule],
    queue: '2026-01-01T00:00:00Z 2026-01-01T00:03:00Z',
    jobs: [...linuxJobs, 'detection-bench'],
    engines: ['linux-x64'],
  },
  {
    title: 'a longer queue switches Linux tests to one job and keeps the minimum Node smoke',
    changed: [engineRule],
    queue: '2026-01-01T00:00:00Z 2026-01-01T00:03:01Z',
    jobs: ['scope', 'build', 'engine', 'lint', 'check-serial', 'node-minimum', 'detection-bench'],
    engines: ['linux-x64'],
  },
  {
    title: 'isolated workflow tests run in lint',
    changed: [capacityTest, '.github/scripts/check-workflow.test.mjs'],
    jobs: ['scope', 'lint'],
    engines: [],
    workflows: ['codeql'],
  },
  {
    title: 'CI capacity retry changes run their tests in lint',
    changed: [capacityScript, capacityTest, 'changes/retry.md'],
    jobs: ['scope', 'lint'],
    engines: [],
    workflows: ['codeql'],
  },
  {
    title: 'CI capacity retry alongside engine code',
    changed: [capacityScript, capacityTest, engineRule],
    jobs: [...linuxJobs, 'detection-bench'],
    engines: ['linux-x64'],
    workflows: engineWorkflows,
  },
  {
    title: 'CI capacity retry on main',
    changed: [capacityScript, capacityTest],
    push: true,
    jobs: [...linuxJobs, 'engine-other', 'check-compat', 'macos'],
    engines: ['darwin-arm64', 'linux-x64', 'win32-x64'],
    windows: 4,
    node22: 4,
  },
  {
    title: 'CI capacity retry with full-ci',
    changed: [capacityScript, capacityTest],
    fullCi: true,
    jobs: [...linuxJobs, 'engine-other', 'check-compat', 'macos', 'editor-package'],
    engines: everyTarget,
    windows: 4,
    node22: 4,
    vsix: everyTarget,
  },
  {
    title: 'Go tests and replay data only',
    changed: [engineTest, engineReplay, 'changes/replay.md'],
    jobs: ['scope', 'lint'],
    engines: [],
    workflows: engineWorkflows,
  },
  {
    title: 'an engine rule alongside its tests and replay data',
    changed: [engineTest, engineReplay, engineRule],
    jobs: [...linuxJobs, 'detection-bench'],
    engines: ['linux-x64'],
    workflows: engineWorkflows,
  },
  {
    title: 'an engine rule',
    changed: [engineRule],
    jobs: [...linuxJobs, 'detection-bench'],
    engines: ['linux-x64'],
    workflows: engineWorkflows,
  },
  {
    title: 'library code only',
    changed: ['lib/performance/db/cli.ts'],
    jobs: [...linuxJobs, 'detection-bench'],
    engines: ['linux-x64'],
    workflows: ['codeql'],
  },
  {
    title: 'shared library code',
    changed: ['lib/shared/reporting/text.ts'],
    jobs: [...linuxJobs, 'detection-bench', 'engine-other', 'editor-package'],
    engines: ['linux-x64', 'win32-x64'],
    vsix: ['linux-x64', 'win32-x64'],
    workflows: ['codeql'],
  },
  {
    title: 'README shipped in the npm package and editor extension',
    changed: ['README.md'],
    jobs: ['scope', 'build', 'lint', 'docs-tests', 'engine', 'node-minimum', 'engine-other', 'editor-package'],
    engines: ['linux-x64', 'win32-x64'],
    vsix: ['linux-x64', 'win32-x64'],
  },
  {
    title: 'documentation shipped only in the npm package',
    changed: ['docs/assets/cli-workflow.gif'],
    jobs: ['scope', 'build', 'lint', 'docs-tests', 'engine', 'node-minimum'],
    engines: ['linux-x64'],
  },
  {
    title: 'documentation only',
    changed: ['docs/quickstart.mdx'],
    jobs: ['scope', 'build', 'lint', 'docs-tests'],
    engines: [],
    workflows: ['codeql'],
  },
  {
    title: 'the editor',
    changed: ['editor/extension.js'],
    jobs: [...linuxJobs, 'engine-other', 'check-compat', 'editor-package'],
    engines: ['linux-x64', 'win32-x64'],
    windows: 2,
    vsix: ['linux-x64', 'win32-x64'],
    workflows: ['codeql'],
  },
  {
    title: 'a packaging script',
    changed: ['scripts/pack-smoke.ts'],
    jobs: [...linuxJobs, 'engine-other', 'check-compat'],
    engines: ['linux-x64', 'win32-x64'],
    windows: 2,
    workflows: ['codeql'],
  },
  {
    title: 'a script no Windows job runs',
    changed: ['scripts/plan-editor-registry.py'],
    jobs: linuxJobs,
    engines: ['linux-x64'],
    workflows: ['codeql'],
  },
  {
    title: 'a workflow check.yml does not use',
    changed: ['.github/workflows/corpus.yml'],
    jobs: linuxJobs,
    engines: ['linux-x64'],
    workflows: ['codeql'],
  },
  {
    title: 'a Windows-only Go file',
    changed: [windowsGoFile],
    jobs: [...linuxJobs, 'detection-bench'],
    engines: ['linux-x64'],
    workflows: [...engineWorkflows, 'go-engine-platforms'],
  },
  {
    title: 'the package manifest',
    changed: ['package.json'],
    jobs: [...linuxJobs, 'detection-bench', 'engine-other', 'check-compat', 'editor-package'],
    engines: ['linux-x64', 'win32-x64'],
    windows: 2,
    vsix: ['linux-x64', 'win32-x64'],
    workflows: ['action-smoke', 'codeql', 'go-engine', 'install-smoke'],
  },
  {
    title: 'the Go toolchain',
    changed: ['.go-version'],
    jobs: [...linuxJobs, 'engine-other', 'check-compat', 'editor-package'],
    engines: ['linux-x64', 'win32-x64'],
    windows: 2,
    vsix: ['linux-x64', 'win32-x64'],
    workflows: ['action-smoke', 'codeql', 'go-engine', 'go-engine-cpu', 'go-engine-platforms', 'install-smoke'],
  },
  {
    title: 'check.yml',
    changed: ['.github/workflows/check.yml'],
    jobs: [...linuxJobs, 'detection-bench', 'engine-other', 'check-compat'],
    engines: ['linux-x64', 'win32-x64'],
    windows: 2,
    workflows: ['codeql'],
  },
  {
    title: 'the launcher that starts the engine',
    changed: ['bin/go-check.ts'],
    jobs: [...linuxJobs, 'detection-bench', 'engine-other', 'check-compat', 'editor-package'],
    engines: ['linux-x64', 'win32-x64'],
    windows: 2,
    vsix: ['linux-x64', 'win32-x64'],
    workflows: ['codeql', 'install-smoke'],
  },
  {
    title: 'an engine rule pushed to main',
    changed: [engineRule],
    push: true,
    jobs: [...linuxJobs, 'detection-bench', 'engine-other', 'check-compat', 'macos'],
    engines: ['darwin-arm64', 'linux-x64', 'win32-x64'],
    windows: 4,
    node22: 4,
  },
  {
    title: 'the package manifest pushed to main',
    changed: ['package.json'],
    push: true,
    jobs: [...linuxJobs, 'detection-bench', 'engine-other', 'check-compat', 'windows-smoke', 'macos', 'editor-package'],
    engines: everyTarget,
    windows: 4,
    node22: 4,
    vsix: everyTarget,
  },
  {
    title: 'an engine rule with full-ci',
    changed: [engineRule],
    fullCi: true,
    jobs: [...linuxJobs, 'detection-bench', 'engine-other', 'check-compat', 'macos', 'editor-package'],
    engines: everyTarget,
    windows: 4,
    node22: 4,
    vsix: everyTarget,
    workflows: engineWorkflows,
  },
];

test('the tooling shortcut requires the retry test and leaves merge groups on normal CI', (context) => {
  assert.ok(check.jobs.lint.steps.some((step) => !step.if && step.run === 'npm run test:workflows'));
  assert.equal(manifest.scripts['test:workflows'], 'node --test ".github/scripts/*.test.mjs"');
  const repository = temporaryRepository(context, ['README.md']);
  repository.change([capacityScript]);
  assert.equal(repository.run(scopeStep.run, { GITHUB_EVENT_NAME: 'pull_request' })['tooling-only'], 'false');
  repository.change([capacityScript, capacityTest]);
  const queued = repository.run(scopeStep.run, { GITHUB_EVENT_NAME: 'merge_group', MERGE_GROUP_BASE: repository.base });
  assert.equal(queued['tooling-only'], 'false');
});

test('check runs the jobs and builds the engines each change needs, and CI passed expects exactly those', (context) => {
  const repository = temporaryRepository(context, ['README.md']);
  const gate = check.jobs.passed.steps.find(({ name }) => name === 'Verify required job results').run;
  const gateSource = gate.match(/node <<'NODE'\n([\s\S]+)\nNODE/)[1];
  for (const expected of cases) {
    repository.change(expected.changed);
    const event = expected.push ? 'push' : 'pull_request';
    const github = { event_name: event, ref: expected.push ? 'refs/heads/main' : 'refs/pull/1/merge' };
    const outputs = repository.run(scopeStep.run, {
      GITHUB_EVENT_NAME: event,
      PUSH_BEFORE: repository.base,
      BUSY_QUEUE_SECONDS: String(scopeStep.env.BUSY_QUEUE_SECONDS),
      STUB_QUEUE: expected.queue ?? '',
      STUB_FULL_CI: String(Boolean(expected.fullCi)),
    });
    const results = startedJobs(outputs, github);
    if (expected.changed.includes(capacityScript)) assert.equal(outputs['package-smoke'], 'false', expected.title);
    const started = Object.keys(results).filter((job) => results[job].result === 'success');
    assert.deepEqual(started.sort(), [...expected.jobs].sort(), expected.title);

    const engines = [
      ...(started.includes('engine') ? check.jobs.engine.strategy.matrix.target : []),
      ...JSON.parse(outputs['engine-targets']),
    ];
    assert.deepEqual(engines.sort(), [...expected.engines].sort(), expected.title);

    const compat = JSON.parse(outputs['compat-matrix']);
    const shards = (system) => compat.filter(({ os }) => os === system);
    assert.equal(shards('windows-latest').length, expected.windows ?? 0, expected.title);
    assert.equal(shards('ubuntu-latest').length, expected.node22 ?? 0, expected.title);
    for (const { os, shard, of } of compat) assert.ok(shard <= of && of === shards(os).length, expected.title);
    if (expected.vsix) assert.deepEqual(vsixTargets(outputs, github).sort(), [...expected.vsix].sort(), expected.title);
    if (expected.workflows)
      assert.deepEqual(pullRequestWorkflows(expected.changed), [...expected.workflows].sort(), expected.title);

    const gateRun = spawnSync(process.execPath, ['-e', gateSource], {
      encoding: 'utf8',
      env: { ...process.env, RESULTS: JSON.stringify(results) },
    });
    assert.equal(gateRun.status, 0, `${expected.title}: ${gateRun.stderr}`);
  }
});

test('Windows process launchers and shutdown paths run the Windows PR shards', (context) => {
  const sources = ['lib/shared/check-watch-process.ts', 'lib/shared/reporting/spawn-checker.ts'];
  const repository = temporaryRepository(context, sources);
  repository.change(['lib/shared/check-watch-process.ts']);
  // Run one real scope decision and ask Git to apply the same pathspec to every other launcher.
  const listSelected =
    'git ls-files -- "${windows_paths[@]}" | while read -r file; do echo "$file=matched"; done >> "$GITHUB_OUTPUT"';
  const github = { event_name: 'pull_request', ref: 'refs/pull/1/merge' };
  const outputs = repository.run(`${scopeStep.run}\n${listSelected}`, {
    GITHUB_EVENT_NAME: github.event_name,
    STUB_FULL_CI: 'false',
  });
  for (const source of sources) assert.equal(outputs[source], 'matched', source);
  assert.equal(startedJobs(outputs, github)['check-compat'].result, 'success');
  const systems = JSON.parse(outputs['compat-matrix']).map(({ os }) => os);
  assert.deepEqual(systems, ['windows-latest', 'windows-latest']);
});

test('Node 22 shards cannot use a cached Node release below the engine minimum', (context) => {
  const repository = temporaryRepository(context, ['README.md']);
  repository.change([engineRule]);
  const outputs = repository.run(scopeStep.run, {
    GITHUB_EVENT_NAME: 'push',
    PUSH_BEFORE: repository.base,
  });
  const minimum = manifest.engines.node.replace(/^>=/, '');
  const node22 = JSON.parse(outputs['compat-matrix']).filter(({ os }) => os === 'ubuntu-latest');
  assert.deepEqual(
    node22.map(({ node }) => node),
    Array(4).fill('^' + minimum),
  );
  const setup = check.jobs['check-compat'].steps.find(({ uses }) => uses?.startsWith('actions/setup-node@'));
  assert.equal(setup.with['node-version'], '${{ matrix.node }}');
});

test('go-engine selects reproducibility builds on pull requests by toolchain, build and packaging paths', (context) => {
  const repository = temporaryRepository(context, ['README.md']);
  const { run: script } = workflow('go-engine').jobs.scope.steps.find(({ id }) => id === 'scope');
  for (const [changed, build] of [
    [engineRule, 'false'],
    ['engine/patches/0001-host.patch', 'true'],
    ['engine/go.sum', 'true'],
    ['engine/third_party/example/LICENSE', 'true'],
    ['package.json', 'true'],
    ['package-lock.json', 'true'],
    ['scripts/go-engine/build.mjs', 'true'],
    ['.github/actions/build-scan-engine/action.yml', 'true'],
    ['.go-version', 'true'],
    ['scripts/go-engine/cpu-gate.mjs', 'false'],
  ]) {
    repository.change([changed]);
    assert.equal(repository.run(script, { GITHUB_EVENT_NAME: 'pull_request' }).build, build, changed);
  }
  // A push, a release (which runs as its caller's push) and a manual run always build.
  repository.change([engineRule]);
  for (const GITHUB_EVENT_NAME of ['push', 'workflow_dispatch'])
    assert.equal(repository.run(script, { GITHUB_EVENT_NAME }).build, 'true', GITHUB_EVENT_NAME);
  const { scope, build } = workflow('go-engine').jobs;
  assert.equal(scope.if, undefined, 'a skipped scope job could skip the jobs of a release');
  for (const [output, started] of [
    ['true', true],
    ['false', false],
  ])
    assert.equal(evaluate(build.if, { needs: { scope: { outputs: { build: output } } } }), started);
});

test('the CPU budget skips PRs limited to Go tests, replays and package pin checks', (context) => {
  const repository = temporaryRepository(context, ['README.md']);
  const steps = workflow('go-engine-cpu').jobs['cpu-budget'].steps;
  const index = steps.findIndex(({ id }) => id === 'workflow');
  assert.equal(steps[index].if, "github.event_name == 'pull_request'");
  for (const [changed, skip] of [
    [[engineTest], true],
    [[engineReplay, 'changes/replay.md'], true],
    [[engineTest, engineRule], false],
    [[engineReplay, 'bin/loadwise.ts'], false],
    [['scripts/go-engine/engine-pins.mjs', 'scripts/go-engine/engine-pins.test.mjs', 'changes/pins.md'], true],
    [['scripts/go-engine/engine-pins.mjs', 'scripts/go-engine/build.mjs'], false],
    [['scripts/go-engine/engine-pins.test.mjs', engineRule], false],
    [['scripts/go-engine/cpu-gate.test.mjs'], false],
  ]) {
    repository.change(changed);
    assert.equal(repository.run(steps[index].run).tests_only === 'true', skip, changed.join(', '));
  }
  for (const step of steps.slice(index + 1)) {
    assert.match(step.if ?? '', /steps\.workflow\.outputs\.tests_only != 'true'/, step.name ?? step.uses ?? step.run);
  }
});

test('the small-machine jobs run on a pull request only when their workflow changed', (context) => {
  const repository = temporaryRepository(context, ['README.md']);
  const { jobs } = workflow('go-engine-cpu');
  const { run: script } = jobs['cpu-budget'].steps.find(({ id }) => id === 'workflow');
  for (const [changed, expected] of [
    [engineRule, false],
    ['.github/workflows/go-engine-cpu.yml', true],
  ]) {
    repository.change([changed]);
    const needs = { 'cpu-budget': { outputs: { 'workflow-changed': repository.run(script).changed ?? '' } } };
    assert.equal(evaluate(jobs['small-machine'].if, { github: { event_name: 'pull_request' }, needs }), expected);
    assert.equal(evaluate(jobs['small-machine'].if, { github: { event_name: 'push' }, needs }), true);
  }
});

test('installation inputs trigger a smoke test before merge', () => {
  const { paths } = workflow('install-smoke').on.pull_request;
  for (const file of ['package-lock.json', 'scripts/go-engine/build-stamp.mjs']) {
    assert.ok(matchesPaths(paths, file), file);
  }
});

test('pull requests leave macOS to main, which runs everything', () => {
  const platforms = workflow('go-engine-platforms').jobs.test.strategy.matrix.include;
  const installs = workflow('install-smoke').jobs.install.strategy.matrix.os;
  const systems = (event_name) => [
    ...evaluate(platforms, { github: { event_name } }).map(({ os }) => os),
    ...evaluate(installs, { github: { event_name } }),
  ];
  assert.ok(!systems('pull_request').some((system) => system.startsWith('macos')));
  for (const event of ['push', 'workflow_dispatch'])
    for (const system of ['macos-latest', 'macos-15-intel']) assert.ok(systems(event).includes(system), event);
});

test('every engine file that behaves differently per system starts the platform tests on a pull request', () => {
  const root = fileURLToPath(new URL('../../', import.meta.url));
  const { paths } = workflow('go-engine-platforms').on.pull_request;
  const listed = (file) => paths.some((pattern) => path.posix.matchesGlob(file, pattern));
  const systemSpecificName = /_(windows|unix|darwin|linux|other)(_test)?\.go$/;
  const systemSpecificCode =
    /^\/\/go:build .*\b(windows|unix|darwin|linux)\b|"syscall"|golang\.org\/x\/sys|runtime\.GOOS|"os\/exec"|os\.PathSeparator|filepath\.(Separator|ListSeparator|VolumeName)/m;
  const missing = ['engine/cmd', 'engine/internal']
    .flatMap((folder) =>
      fs.readdirSync(path.join(root, folder), { recursive: true }).map((name) => `${folder}/${name}`),
    )
    .map((file) => file.replaceAll('\\', '/'))
    .filter((file) => file.endsWith('.go') && !file.includes('/testdata/') && !listed(file))
    .filter(
      (file) =>
        systemSpecificName.test(file) || systemSpecificCode.test(fs.readFileSync(path.join(root, file), 'utf8')),
    );
  assert.deepEqual(missing, [], 'add these to on.pull_request.paths of go-engine-platforms.yml');
  for (const file of paths.filter((pattern) => !pattern.includes('*')))
    assert.ok(fs.existsSync(path.join(root, file)), file);
});

test('docs tests use exactly one engine and wait for required builds', () => {
  const docs = check.jobs['docs-tests'];
  assert.ok(docs.needs.includes('engine'));
  assert.equal(docs['runs-on'], check.jobs.engine['runs-on']);
  const providers = docs.steps.filter(({ uses }) => uses?.endsWith('scan-engine'));
  for (const packaged of [false, true]) {
    const needs = {
      scope: { result: 'success', outputs: { 'docs-only': 'true', 'package-smoke': String(packaged) } },
      build: { result: 'success' },
      engine: { result: packaged ? 'success' : 'skipped' },
    };
    assert.equal(evaluate(docs.if, { needs }), true);
    assert.equal(evaluate(docs.if, { needs: { ...needs, engine: { result: 'skipped' } } }), !packaged);
    const active = providers.filter((step) => evaluate(step.if ?? 'true', { needs }));
    assert.deepEqual(
      active.map(({ uses }) => uses),
      [packaged ? './.github/actions/scan-engine' : './.github/actions/build-scan-engine'],
    );
    for (const job of docs.needs) {
      assert.equal(evaluate(docs.if, { needs: { ...needs, [job]: { ...needs[job], result: 'failure' } } }), false);
    }
  }
});
