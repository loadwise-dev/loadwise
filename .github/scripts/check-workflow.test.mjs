import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';
import { parse } from 'yaml';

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
  results['check-serial'].result = 'skipped';
  results['detection-bench'].result = 'skipped';
  results['windows-smoke'].result = 'skipped';
  const verify = () =>
    spawnSync(process.execPath, ['-e', source], {
      encoding: 'utf8',
      env: { ...process.env, RESULTS: JSON.stringify(results) },
    });
  const passing = verify();
  assert.equal(passing.status, 0, passing.stderr);
  results.scope.outputs = { 'full-matrix': 'true', 'package-smoke': 'true' };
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

test('Ubuntu compatibility shards cannot use a cached Node release below the engine minimum', () => {
  const job = check.jobs['check-compat'];
  const shards = job.strategy.matrix.include.filter(({ os }) => os === 'ubuntu-latest');
  assert.deepEqual(
    shards.map(({ shard }) => shard),
    [1, 2, 3, 4],
  );
  const minimum = manifest.engines.node.replace(/^>=/, '');
  for (const shard of shards) assert.equal(shard.node, '^' + minimum);
  const setup = job.steps.find(({ uses }) => uses?.startsWith('actions/setup-node@'));
  assert.equal(setup.with['node-version'], '${{ matrix.node }}');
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
});

test('the Go test shards of each system leave no package out', () => {
  for (const name of ['go-engine', 'go-engine-platforms']) {
    const { include } = workflow(name).jobs.test.strategy.matrix;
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
  const versions = new Map();
  for (const folder of ['workflows', 'actions']) {
    const directory = fileURLToPath(new URL(`../${folder}/`, import.meta.url));
    for (const file of fs.readdirSync(directory, { recursive: true }).filter((name) => name.endsWith('.yml'))) {
      const text = fs.readFileSync(path.join(directory, file), 'utf8');
      for (const [, version] of text.matchAll(/(?:GO_VERSION|go-version): '([\d.]+)'/g)) versions.set(file, version);
    }
  }
  assert.ok(versions.size > 1);
  assert.equal(new Set(versions.values()).size, 1, JSON.stringify([...versions]));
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
