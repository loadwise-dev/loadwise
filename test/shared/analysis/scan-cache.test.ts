import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { createTempDirectory, removeTempDirectory } from '../temp-project.js';
import type { TestContext } from 'node:test';

import { selectPillars } from '../../../lib/shared/reporting/pillars.js';
import { runChecker } from '../../../lib/shared/reporting/run-checker.js';
import { runners, runPillars } from '../../../lib/shared/reporting/pillar-runners.js';
import { cachedRun, stats, withSharedInputFingerprint } from '../../../lib/shared/analysis/scan-cache.js';
import { gitFileListing, unmodifiedBlobIds } from '../../../lib/shared/analysis/scan-cache-git.js';
import { collectObservations, extraInputs } from '../../../lib/shared/analysis/scan-cache-observations.js';
import { isGeneratedCacheFile, readCacheBytes } from '../../../lib/shared/analysis/scan-cache-storage.js';
import { nextPublishedEnvKeys } from '../../../lib/shared/analysis/next-env-config.js';
import { resetCoverageNotes } from '../../../lib/shared/reporting/coverage-notes.js';
import { scanProjectFiles } from '../../../lib/security/files/index.js';
import { discoverWorkspaces } from '../../../lib/shared/workspaces.js';
import { packagePath, packageRoot } from '../../../lib/shared/package-root.js';
import { loadConfig } from '../../../lib/shared/config.js';
import { rulePackFingerprint } from '../../../lib/shared/reporting/rule-pack-fingerprint.js';
import { isOutsideSourceSignal, sourceWatchSpawn } from '../../../lib/shared/analysis/scan-cache-sources.js';
import {
  loadwisePackages,
  loadwisePackageVersions,
} from '../../../lib/shared/analysis/scan-cache-loadwise-packages.js';
import { executable } from '../../../lib/performance/engine/native-runtime.js';
import { isPathInsideOrEqual } from '../../../lib/shared/system/path-inside.js';
import { reviewFirstOptInConfig } from '../show-review-first.js';

// manual-session.cjs turns the cache off for every other test.
delete process.env.LOADWISE_NO_CACHE;

function nativeSkipReason(): string | false {
  const [major, minor] = process.versions.node.split('.').map(Number);
  if (major < 22 || (major === 22 && minor < 13)) return 'native requires Node 22.13+';
  try {
    executable();
    return false;
  } catch {
    return 'optional native compiler is absent';
  }
}
const nativeSkip = nativeSkipReason();

const duplicatedSource = Array.from({ length: 3 }, (_unused, index) =>
  [
    `export function compute${index}(values: number[]) {`,
    '  let total = 0;',
    '  for (const value of values) {',
    '    if (value > 10) total += value * 2;',
    '    else if (value > 5) total += value;',
    '    else total -= value;',
    '  }',
    '  return total;',
    '}',
  ].join('\n'),
).join('\n');

// Each test gets its own cache folder, so it never reads or fills the user's cache.
function isolateCache(context: TestContext) {
  const cacheRoot = createTempDirectory('loadwise-scan-cache-', os.tmpdir());
  const variables = [
    'LOCALAPPDATA',
    'XDG_CACHE_HOME',
    'LOADWISE_NO_CACHE',
    'LOADWISE_SCAN_CACHE_DEBUG',
    'LOADWISE_SCAN_CACHE_ROOT',
    'LOADWISE_SCAN_CACHE_MAX_ENTRIES',
  ];
  const saved = variables.map((name) => [name, process.env[name]] as const);
  for (const name of variables) delete process.env[name];
  process.env.LOCALAPPDATA = cacheRoot;
  process.env.XDG_CACHE_HOME = cacheRoot;
  context.after(() => {
    for (const [name, value] of saved) {
      if (value === undefined) delete process.env[name];
      else process.env[name] = value;
    }
    removeTempDirectory(cacheRoot);
  });
  return cacheRoot;
}

function project(context: TestContext, { git = true } = {}) {
  const root = createTempDirectory('loadwise-scan-cache-project-', os.tmpdir());
  context.after(() => removeTempDirectory(root));
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  fs.writeFileSync(path.join(root, 'math.ts'), duplicatedSource);
  if (git) spawnSync('git', ['init', '-q'], { cwd: root, windowsHide: true });
  return root;
}

function counts(): Record<string, number> {
  return { ...stats };
}

function delta(before: Record<string, number>) {
  return Object.fromEntries(Object.entries(stats).map(([name, count]) => [name, count - (before[name] ?? 0)]));
}

function countedMaintainabilityScan(root: string) {
  let executions = 0;
  return (...flags: string[]) =>
    cachedRun(['maint', '.', ...flags], root, async (recordFingerprint) => {
      recordFingerprint?.(rulePackFingerprint(loadConfig({ directory: root })?.declarativeRules));
      return { code: 0, stdout: String(++executions), stderr: '' };
    });
}

test('an identical rerun replays the stored report byte for byte', async (context) => {
  isolateCache(context);
  const root = project(context);
  const before = counts();
  const first = await runChecker(['maint', '.', '--json'], root);
  const second = await runChecker(['maint', '.', '--json'], root);
  assert.deepEqual(delta(before), { hits: 1, misses: 1, bypasses: 0 });
  assert.ok([0, 1].includes(first.code), first.stderr);
  assert.deepEqual(second, first);
});

test('an ignored mixed-case lockfile in a source folder invalidates a cached scan', async (context) => {
  isolateCache(context);
  const root = project(context);
  const folder = path.join(root, 'nested');
  fs.mkdirSync(folder);
  fs.writeFileSync(path.join(folder, 'entry.ts'), 'export const answer = 42;');
  fs.writeFileSync(path.join(root, '.gitignore'), 'Cargo.lock\n');
  const scan = countedMaintainabilityScan(root);
  const lockfile = path.join(folder, 'Cargo.lock');
  assert.equal((await scan('--json')).stdout, '1');
  fs.writeFileSync(lockfile, 'version = 3');
  assert.equal((await scan('--json')).stdout, '2');
  assert.equal((await scan('--json')).stdout, '2');
  fs.writeFileSync(lockfile, 'version = 4');
  assert.equal((await scan('--json')).stdout, '3');
});

test('removing an ignored virtual environment marker restores cached-out sources', async (context) => {
  isolateCache(context);
  const root = project(context);
  const marker = path.join(root, 'venv', 'pyvenv.cfg');
  fs.mkdirSync(path.dirname(marker));
  fs.writeFileSync(path.join(root, '.gitignore'), 'pyvenv.cfg\n');
  fs.writeFileSync(marker, '');
  fs.writeFileSync(path.join(root, 'venv', 'client.ts'), 'export const client = 1;');
  const scan = () => runChecker(['maint', '.', '--json'], root);
  const before = counts();
  const excluded = await scan();
  assert.doesNotMatch(excluded.stdout, /venv\/client\.ts/);
  assert.deepEqual(await scan(), excluded);
  fs.unlinkSync(marker);
  const included = await scan();
  assert.match(included.stdout, /venv\/client\.ts/);
  assert.deepEqual(delta(before), { hits: 1, misses: 2, bypasses: 0 });
});

test('the mixed Git inventory discards stale blob ids if the index changes during a scan', async (context) => {
  const root = project(context);
  const name = 'math with spaces.ts';
  const file = path.join(root, name);
  const stage = (text: string) => {
    fs.writeFileSync(file, text);
    const run = spawnSync('git', ['add', '--', name], { cwd: root, windowsHide: true });
    assert.equal(run.status, 0, run.stderr.toString());
  };
  stage('export const n = 1;');
  const listing = gitFileListing(root);
  assert.ok(listing);
  assert.deepEqual(listing.names, new Set(['math.ts', 'package.json', name]));
  assert.deepEqual(listing.tracked, new Set([name]));
  assert.ok((await unmodifiedBlobIds(root, listing.indexed)).has(name));
  stage('export const n = 2;');
  assert.equal((await unmodifiedBlobIds(root, listing.indexed)).size, 0);
});

test('cache reads tolerate short reads, reject early EOF and preserve the descriptor position', (context) => {
  const root = project(context, { git: false });
  const file = path.join(root, 'sample.txt');
  const sample = 'abcdef';
  fs.writeFileSync(file, sample);
  const descriptor = fs.openSync(file, 'r');
  context.after(() => fs.closeSync(descriptor));
  const read = fs.readSync;
  const chunkSize = 2;
  context.mock.method(fs, 'readSync', (fd: number, bytes: Buffer, offset: number, length: number, position: number) =>
    read(fd, bytes, offset, Math.min(length, chunkSize), position),
  );
  const result = Buffer.alloc(sample.length);
  assert.equal(readCacheBytes(descriptor, result), true);
  assert.equal(result.toString(), sample);
  assert.equal(readCacheBytes(descriptor, Buffer.alloc(sample.length + 1)), false);
  assert.equal(read(descriptor, result, 0, result.length, null), result.length);
});

test('cache identity distinguishes inodes beyond safe integer precision', (context) => {
  const root = project(context, { git: false });
  const key = 'a'.repeat(64);
  const file = path.join(root, key + '.json');
  fs.writeFileSync(file, JSON.stringify({ kind: 'loadwise-scan-cache/v1', key, report: {} }), { mode: 0o600 });
  assert.equal(isGeneratedCacheFile(file), true);
  const entry = fs.lstatSync(file, { bigint: true });
  const inode = BigInt(Number.MAX_SAFE_INTEGER) + 1n;
  context.mock.method(fs, 'lstatSync', () => Object.assign(Object.create(entry), { ino: inode }));
  context.mock.method(fs, 'fstatSync', () => Object.assign(Object.create(entry), { ino: inode + 1n }));
  assert.equal(isGeneratedCacheFile(file), false);
});

test('missing module probes share parent resolution but check every candidate on every pass', (context) => {
  const root = fs.realpathSync.native(project(context, { git: false }));
  const parent = path.join(root, 'generated');
  fs.mkdirSync(parent);
  const names = ['generated/client.ts', 'generated/client.js', 'generated/client.d.ts'];
  const seen = new Map(names.map((name) => [name, 'missing']));
  const resolves = context.mock.method(fs.realpathSync, 'native');
  const check = () => extraInputs(root, new Set(), seen, Infinity);
  assert.deepEqual(check()?.names, names);
  assert.equal(resolves.mock.calls.filter((call) => call.arguments[0] === parent).length, 1);
  fs.writeFileSync(path.join(root, names[2]), 'export function save(): void;');
  assert.equal(check(), undefined);
  assert.equal(resolves.mock.calls.filter((call) => call.arguments[0] === parent).length, 2);
});

test('ignored modules invalidate cached callers on creation, change, deletion and resolution', async (context) => {
  isolateCache(context);
  const root = project(context);
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  fs.writeFileSync(path.join(root, '.gitignore'), 'generated/\n');
  fs.writeFileSync(
    path.join(root, 'tsconfig.json'),
    '{"compilerOptions":{"target":"ES2022","types":[]},"files":["app.ts"]}',
  );
  fs.writeFileSync(
    path.join(root, 'app.ts'),
    "import { persist } from './generated/client.js';\nexport async function save() { persist(); }\n",
  );
  const generated = path.join(root, 'generated');
  const client = path.join(generated, 'client.ts');
  const asynchronous = "export async function persist() { throw new Error('unavailable'); }\n";
  const scan = () => runChecker(['rel', '-p', '.', '--json'], root);
  async function check(expected: boolean) {
    const before = counts();
    const updated = await scan();
    assert.equal(delta(before).hits, 0, updated.stderr);
    assert.equal(updated.code, expected ? 1 : 0, updated.stdout + updated.stderr);
    assert.equal(
      JSON.parse(updated.stdout).findings.some(
        (finding: { ruleId: string; line: number }) => finding.ruleId === 'floating-promise' && finding.line === 2,
      ),
      expected,
    );
    assert.deepEqual(await scan(), updated);
    assert.equal(delta(before).hits, 1, 'unchanged inputs should replay');
    process.env.LOADWISE_NO_CACHE = '1';
    try {
      assert.deepEqual(updated, await scan());
    } finally {
      delete process.env.LOADWISE_NO_CACHE;
    }
  }
  await check(false);
  fs.mkdirSync(generated);
  fs.writeFileSync(client, asynchronous);
  await check(true);
  fs.writeFileSync(client, 'export function persist() {}\n');
  await check(false);
  fs.unlinkSync(client);
  await check(false);
  fs.writeFileSync(client, asynchronous);
  await check(true);
});

test('only callers awaiting the same input snapshot share ignored-file checks', async (context) => {
  isolateCache(context);
  const root = project(context);
  const workspaces = ['first', 'second'].map((name) => path.join(root, name));
  for (const folder of workspaces) fs.mkdirSync(folder);
  const dependency = path.join(root, 'generated.ts');
  fs.writeFileSync(path.join(root, '.gitignore'), 'generated.ts\n');
  fs.writeFileSync(dependency, 'export const version = 1;');
  const scan = (directory: string) =>
    cachedRun(['rel', '--json'], directory, async (_receive, watch) => {
      const { dev, ino, mode, size, mtimeMs, ctimeMs } = fs.lstatSync(dependency);
      const stamp = [dev, ino, mode, size, mtimeMs, ctimeMs].join(':');
      watch?.onMessage?.({ kind: 'loadwise:repository-inputs', entries: [['generated.ts', stamp]] });
      return { code: 0, stdout: 'result', stderr: '' };
    });
  for (const workspace of workspaces) await scan(workspace);
  const before = counts();
  const opens = context.mock.method(fs, 'openSync');
  await withSharedInputFingerprint(() => Promise.all([scan(workspaces[0]), ...workspaces.map(scan)]));
  assert.deepEqual(delta(before), { hits: 3, misses: 0, bypasses: 0 });
  const target = fs.realpathSync.native(dependency);
  const reads = opens.mock.calls.filter(({ arguments: [file] }) => file === target);
  assert.equal(reads.length, workspaces.length);
});

test('a missing dependency that appears before a scan finishes prevents storage', async (context) => {
  isolateCache(context);
  const root = project(context);
  fs.writeFileSync(path.join(root, '.gitignore'), 'generated.ts\n');
  const args = ['rel', '--json'];
  const before = counts();
  await cachedRun(args, root, async (_receive, watch) => {
    assert.ok(watch?.onMessage);
    watch.onMessage({ kind: 'loadwise:repository-inputs', entries: [['generated.ts', 'missing']] });
    fs.writeFileSync(path.join(root, 'generated.ts'), 'export const id = 1;');
    return { code: 0, stdout: 'before creation', stderr: '' };
  });
  const second = await cachedRun(args, root, async () => ({ code: 1, stdout: 'after creation', stderr: '' }));
  assert.equal(second.stdout, 'after creation');
  assert.deepEqual(await cachedRun(args, root, async () => assert.fail('the stable report should replay')), second);
  assert.deepEqual(delta(before), { hits: 1, misses: 2, bypasses: 0 });
});

test('a listed file rewritten after the key was hashed is not stored under the old contents', async (context) => {
  isolateCache(context);
  const root = project(context);
  const file = path.join(root, 'math.ts');
  const args = ['rel', '--json'];
  const before = counts();
  await cachedRun(args, root, async (_receive, watch) => {
    // An editor saves between the parent's hash and the child's read; the final stat still matches the child's.
    fs.writeFileSync(file, 'export const version = 2;\n');
    const { dev, ino, mode, size, mtimeMs, ctimeMs } = fs.lstatSync(file);
    const observed = [dev, ino, mode, size, mtimeMs, ctimeMs].join(':');
    watch?.onMessage?.({ kind: 'loadwise:repository-inputs', entries: [['math.ts', observed]] });
    return { code: 0, stdout: 'version 2', stderr: '' };
  });
  fs.writeFileSync(file, duplicatedSource);
  const restored = await cachedRun(args, root, async () => ({ code: 0, stdout: 'version 1', stderr: '' }));
  assert.equal(restored.stdout, 'version 1');
  assert.deepEqual(delta(before), { hits: 0, misses: 2, bypasses: 0 });
});

test('an ignored Loadwise config that cannot be fingerprinted bypasses the cache', async (context) => {
  isolateCache(context);
  const root = project(context);
  fs.writeFileSync(path.join(root, '.gitignore'), 'loadwise.config.json\n');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), '{');
  const scan = () => cachedRun(['perf', '--json'], root, async () => ({ code: 0, stdout: 'scanned', stderr: '' }));
  const before = counts();
  await scan();
  await scan();
  assert.deepEqual(delta(before), { hits: 0, misses: 0, bypasses: 2 });
});

test('a nested install below an ignored owner cannot reuse a stale report', async (context) => {
  isolateCache(context);
  const root = project(context);
  fs.writeFileSync(path.join(root, '.gitignore'), 'generated/\n');
  const dependency = path.join(root, 'generated', 'node_modules', 'lookup', 'index.d.ts');
  fs.mkdirSync(path.dirname(dependency), { recursive: true });
  fs.writeFileSync(dependency, 'export type Lookup = number;');
  const scan = () =>
    cachedRun(['rel', '--json'], root, async (_receive, watch) => {
      const seen = new Map<string, string>();
      if (await watchedReadSignals(root, [], syncRead, dependency, seen)) watch?.onOutsideSource();
      watch?.onMessage?.({ kind: 'loadwise:repository-inputs', entries: [...seen] });
      return { code: 0, stdout: fs.readFileSync(dependency, 'utf8'), stderr: '' };
    });
  assert.match((await scan()).stdout, /number/);
  fs.writeFileSync(dependency, 'export type Lookup = string;');
  assert.match((await scan()).stdout, /string/);
});

test('editing only a re-exported webhook handler refreshes the cached route finding', async (context) => {
  isolateCache(context);
  const root = project(context);
  fs.cpSync(packagePath('bench/recall/cases/detection-rel-webhooks-reexport'), root, { recursive: true });
  const route = 'app/api/webhooks/stripe/route.ts';
  const scan = () => runChecker(['rel', route, '--json', '--engine', 'js', '--include-contextual'], root);
  const before = counts();
  const initial = await scan();
  // The webhook finding is contextual, so listing it does not fail the run.
  assert.equal(initial.code, 0, initial.stdout + initial.stderr);
  const { findings } = JSON.parse(initial.stdout);
  assert.ok(
    findings.some(
      ({ ruleId, file }: { ruleId: string; file: string }) =>
        ruleId === 'webhook-missing-idempotency-check' && path.resolve(root, file) === path.join(root, route),
    ),
    initial.stdout,
  );
  assert.deepEqual(await scan(), initial);
  assert.deepEqual(delta(before), { hits: 1, misses: 1, bypasses: 0 });

  const handler = path.join(root, 'lib', 'stripe.ts');
  const edited = fs.readFileSync(handler, 'utf8').replace('Payment.create(', 'Payment.findOne(');
  fs.writeFileSync(handler, edited);

  const updated = await scan();
  assert.equal(updated.code, 0, updated.stdout + updated.stderr);
  assert.deepEqual(JSON.parse(updated.stdout).findings, []);
  assert.deepEqual(await scan(), updated);
  assert.deepEqual(delta(before), { hits: 2, misses: 2, bypasses: 0 });
});

test('maintainability caches only reports that used the selected rule pack snapshot', async (context) => {
  isolateCache(context);
  const root = project(context);
  const selected = path.join(root, 'selected');
  fs.mkdirSync(selected);
  const pack = 'app.loadwise-rules.json';
  fs.writeFileSync(path.join(root, '.gitignore'), pack + '\n');
  fs.writeFileSync(path.join(selected, 'loadwise.config.json'), JSON.stringify({ rulePacks: [pack] }));
  function writePack(module: string) {
    fs.writeFileSync(
      path.join(selected, pack),
      JSON.stringify({
        version: 1,
        namespace: 'test',
        rules: [{ id: 'avoid-module', kind: 'forbid-static-import', module, message: 'Use a different module.' }],
      }),
    );
  }
  let calls = 0;
  const scan = (transientModule?: string, sendFingerprint = true) =>
    cachedRun(['maint', '--json', '--ignore', 'unreferenced-file', 'selected'], root, async (recordFingerprint) => {
      if (transientModule) writePack(transientModule);
      const rules = loadConfig({ directory: selected })?.declarativeRules;
      if (sendFingerprint) {
        recordFingerprint?.(rulePackFingerprint(rules));
      }
      if (transientModule) writePack('first');
      return { code: 0, stderr: '', stdout: String(++calls) };
    });
  writePack('first');
  // The child observed a transient pack edit. The old contents are back before the result arrives.
  assert.equal((await scan('transient')).stdout, '1');
  assert.equal((await scan()).stdout, '2');
  assert.equal((await scan()).stdout, '2');
  writePack('other');
  assert.equal((await scan(undefined, false)).stdout, '3');
  assert.equal((await scan()).stdout, '4');
  assert.equal((await scan()).stdout, '4');
});

test('an unchanged working-tree file becomes a new Security input when staged', async (context) => {
  isolateCache(context);
  const root = project(context);
  fs.writeFileSync(path.join(root, 'Dockerfile'), 'FROM scratch\n');
  const run = () =>
    cachedRun(['sec', '--json'], root, async () => ({
      code: 0,
      stdout: JSON.stringify(scanProjectFiles([root]).scannedFiles),
      stderr: '',
    }));
  assert.equal((await run()).stdout, '0');
  assert.equal((await run()).stdout, '0');
  const stage = spawnSync('git', ['add', '--', 'Dockerfile'], { cwd: root, encoding: 'utf8', windowsHide: true });
  assert.equal(stage.status, 0, stage.stderr);
  assert.equal((await run()).stdout, '1');
  assert.equal((await run()).stdout, '1');
  const unstage = spawnSync('git', ['rm', '--cached', '--', 'Dockerfile'], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(unstage.status, 0, unstage.stderr);
  assert.equal((await run()).stdout, '0');
});

test('reused TypeScript base config contents are read once per cache attempt', async (context) => {
  isolateCache(context);
  const root = fs.realpathSync.native(project(context));
  const base = path.join(root, 'tsconfig.json');
  fs.writeFileSync(base, '{"compilerOptions":{"strict":false}}');
  const fixedTime = new Date('2024-01-01T00:00:00Z');
  fs.utimesSync(base, fixedTime, fixedTime);
  for (const name of ['tsconfig.app.json', 'tsconfig.tools.json']) {
    fs.writeFileSync(path.join(root, name), '{"extends":"./tsconfig.json","files":["math.ts"]}');
  }
  const reads = context.mock.method(fs, 'readFileSync');
  const baseReads = () =>
    reads.mock.calls.filter(
      ({ arguments: [filename] }) => typeof filename === 'string' && path.resolve(filename) === base,
    ).length;
  let executions = 0;
  const run = () =>
    cachedRun(['perf', '-p', 'tsconfig.app.json', '--json'], root, async () => ({
      code: 0,
      stdout: String(++executions),
      stderr: '',
    }));
  assert.equal((await run()).stdout, '1');
  assert.equal(baseReads(), 1);
  assert.equal((await run()).stdout, '1');
  assert.equal(baseReads(), 2);
  const times = fs.statSync(base);
  fs.writeFileSync(base, '{"compilerOptions":{"strict":true }}');
  fs.utimesSync(base, times.atime, times.mtime);
  const restored = fs.statSync(base);
  assert.equal(restored.size, times.size);
  assert.equal(restored.mtimeMs, times.mtimeMs);
  assert.equal((await run()).stdout, '2');
  assert.equal(baseReads(), 3);
});

test('cached text checker runs retain automatic fix availability outside stdout', async (context) => {
  isolateCache(context);
  const root = project(context);
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  fs.copyFileSync(packagePath('examples/slow.ts'), path.join(root, 'math.ts'));
  const before = counts();
  const first = await runChecker(['perf', '-p', '.'], root);
  const second = await runChecker(['perf', '-p', '.'], root);
  assert.deepEqual(delta(before), { hits: 1, misses: 1, bypasses: 0 });
  assert.equal(first.hasAutomaticFixes, true, first.stdout + first.stderr);
  assert.doesNotMatch(first.stdout, /loadwise:automatic-fixes-available/);
  assert.deepEqual(second, first);
});

test('checkers started together hash repository files once and the next check hashes them afresh', async (context) => {
  isolateCache(context);
  const root = project(context);
  const source = path.join(root, 'math.ts');
  const config = path.join(root, 'tsconfig.json');
  fs.writeFileSync(path.join(root, '.gitignore'), 'tsconfig.json\n');
  fs.writeFileSync(config, '{}');
  const reads = context.mock.method(fs, 'readFileSync');
  const selected = selectPillars({ only: 'perf,maint' });
  for (const { name } of selected) {
    context.mock.method(runners, name, () =>
      cachedRun([name, '--json'], root, async () => ({ code: 0, stdout: name, stderr: '' })),
    );
  }
  const scan = () =>
    runPillars(selected, () => ({ directory: root, flags: ['--json'], workspaces: [], relative: (target) => target }));
  const fileReads = (name: string) =>
    reads.mock.calls.filter(
      ({ arguments: [filename] }) => typeof filename === 'string' && path.basename(filename) === name,
    ).length;
  const first = await scan();
  assert.equal(fileReads('math.ts'), 1);
  assert.equal(fileReads('tsconfig.json'), 1);
  fs.appendFileSync(source, '\nexport const extra = 1;\n');
  const before = counts();
  assert.deepEqual(await scan(), first);
  assert.equal(fileReads('math.ts'), 2);
  assert.equal(fileReads('tsconfig.json'), 2);
  assert.deepEqual(delta(before), { hits: 0, misses: 2, bypasses: 0 });
});

test('an install that rewrites node_modules misses even though git ignores it', async (context) => {
  isolateCache(context);
  const root = project(context);
  fs.writeFileSync(path.join(root, '.gitignore'), 'node_modules\n');
  fs.mkdirSync(path.join(root, 'node_modules'));
  fs.writeFileSync(path.join(root, 'node_modules', '.package-lock.json'), '{}');
  const scan = countedMaintainabilityScan(root);
  assert.equal((await scan('--json')).stdout, '1');
  const before = counts();
  fs.writeFileSync(path.join(root, 'node_modules', '.package-lock.json'), '{"packages":{}}');
  assert.equal((await scan('--json')).stdout, '2');
  assert.equal((await scan('--json')).stdout, '2');
  assert.deepEqual(delta(before), { hits: 1, misses: 1, bypasses: 0 });
});

test('inferred app and service installs invalidate their source scan cache', async (context) => {
  isolateCache(context);
  const root = project(context);
  const app = path.join(root, 'apps', 'web');
  const modules = path.join(app, 'node_modules');
  fs.mkdirSync(modules, { recursive: true });
  fs.writeFileSync(path.join(root, '.gitignore'), 'node_modules\n');
  fs.writeFileSync(path.join(app, 'tsconfig.json'), '{"include":["index.ts"]}');
  fs.writeFileSync(path.join(app, 'index.ts'), 'export const value = true;\n');
  const installMarker = path.join(modules, '.package-lock.json');
  fs.writeFileSync(installMarker, '{}');

  let scans = 0;
  const scan = () =>
    cachedRun(['perf', '-p', '.', '--json'], root, async () => ({ code: 0, stdout: String(++scans), stderr: '' }));
  assert.equal((await scan()).stdout, '1');
  assert.equal((await scan()).stdout, '1');
  fs.writeFileSync(installMarker, '{"packages":{}}');
  assert.equal((await scan()).stdout, '2');
});

test('cached Next publication follows ignored config conflicts and package boundaries', async (context) => {
  isolateCache(context);
  const root = project(context);
  const sourceDirectory = path.join(root, 'src');
  fs.mkdirSync(sourceDirectory);
  const source = path.join(sourceDirectory, 'client.ts');
  fs.writeFileSync(source, "'use client'; export const url = process.env.apiUrl;");
  fs.writeFileSync(path.join(root, '.gitignore'), 'next.config.*\nsrc/package.json\n');
  fs.writeFileSync(path.join(root, 'next.config.js'), "module.exports = { env: { apiUrl: '' } }");
  const scan = () =>
    cachedRun(['rel', '-p', '.', '--json'], root, async () => ({
      code: 0,
      stdout: String(nextPublishedEnvKeys(source).has('apiUrl')),
      stderr: '',
    }));
  assert.equal((await scan()).stdout, 'true');
  const conflict = path.join(root, 'next.config.mjs');
  fs.mkdirSync(conflict);
  assert.equal((await scan()).stdout, 'false');
  fs.rmdirSync(conflict);
  assert.equal((await scan()).stdout, 'true');
  fs.writeFileSync(path.join(sourceDirectory, 'package.json'), '{}');
  assert.equal((await scan()).stdout, 'false');
});

test('package-local installs refresh workspace findings that depend on installed types', async (context) => {
  isolateCache(context);
  const root = project(context);
  const packageDirectory = path.join(root, 'packages', 'web');
  const installDirectory = path.join(packageDirectory, 'node_modules');
  const dependencyDirectory = path.join(installDirectory, 'lookup');
  const dependencyTypes = path.join(dependencyDirectory, 'index.d.ts');
  const installMarker = path.join(installDirectory, '.package-lock.json');
  fs.mkdirSync(dependencyDirectory, { recursive: true });
  fs.writeFileSync(path.join(root, '.gitignore'), 'node_modules\n');
  fs.writeFileSync(path.join(root, 'package.json'), '{"workspaces":["packages/*"]}');
  fs.writeFileSync(path.join(packageDirectory, 'package.json'), '{"name":"web"}');
  fs.writeFileSync(
    path.join(packageDirectory, 'index.ts'),
    [
      "import type { Lookup } from 'lookup';",
      'export function select(rows: number[], ids: Lookup) { return rows.filter(row => ids.includes(row)); }',
    ].join('\n'),
  );
  fs.writeFileSync(path.join(dependencyDirectory, 'package.json'), '{"name":"lookup","types":"index.d.ts"}');
  fs.writeFileSync(dependencyTypes, 'export type Lookup = { includes(value: number): boolean };');
  fs.writeFileSync(installMarker, '{}');

  const scans = ['.', 'packages/web'].map(
    (target) => () => runChecker(['perf', '-p', target, '--json', '--engine', 'js', '--include-contextual'], root),
  );
  const before = counts();
  for (const scan of scans) {
    const first = await scan();
    assert.equal(first.code, 0, first.stdout + first.stderr);
    assert.equal(JSON.parse(first.stdout).scannedFiles, 1);
    assert.deepEqual(await scan(), first);
  }

  fs.writeFileSync(dependencyTypes, 'export type Lookup = readonly number[];');
  fs.writeFileSync(installMarker, '{"packages":{"node_modules/lookup":{"version":"2.0.0"}}}');

  for (const scan of scans) {
    const updated = await scan();
    // The finding is contextual (array size unknown), so listing it does not fail the run.
    assert.equal(updated.code, 0, updated.stdout + updated.stderr);
    assert.match(updated.stdout, /"ruleId":\s*"array-repeated-membership"/);
    assert.deepEqual(await scan(), updated);
  }
  assert.deepEqual(delta(before), { hits: 4, misses: 4, bypasses: 0 });
});

test('editing a source file or changing the args misses', async (context) => {
  isolateCache(context);
  const root = project(context);
  const scan = countedMaintainabilityScan(root);
  assert.equal((await scan('--json')).stdout, '1');
  const before = counts();
  fs.appendFileSync(path.join(root, 'math.ts'), '\nexport const extra = 1;\n');
  assert.equal((await scan('--json')).stdout, '2');
  assert.equal((await scan()).stdout, '3');
  assert.deepEqual(delta(before), { hits: 0, misses: 2, bypasses: 0 });
});

test('LOADWISE_NO_CACHE and fix-style flags bypass the cache', async (context) => {
  isolateCache(context);
  const root = project(context);
  const scan = countedMaintainabilityScan(root);
  assert.equal((await scan('--json')).stdout, '1');
  process.env.LOADWISE_NO_CACHE = '1';
  const before = counts();
  assert.equal((await scan('--json')).stdout, '2');
  assert.equal((await scan('--json')).stdout, '3');
  delete process.env.LOADWISE_NO_CACHE;
  assert.equal((await scan('--json', '--staged')).stdout, '4');
  assert.deepEqual(delta(before), { hits: 0, misses: 0, bypasses: 3 });
  assert.equal((await scan('--json')).stdout, '1');
});

test('an uncommitted-lines scan bypasses the cache because the key does not include HEAD', async (context) => {
  isolateCache(context);
  const root = project(context);
  const scan = countedMaintainabilityScan(root);
  const before = counts();
  assert.equal((await scan('--json', '--uncommitted')).stdout, '1');
  assert.equal((await scan('--json', '--uncommitted')).stdout, '2');
  assert.deepEqual(delta(before), { hits: 0, misses: 0, bypasses: 2 });
});

test('a folder outside git runs uncached', async (context) => {
  isolateCache(context);
  const root = project(context, { git: false });
  // A temp folder nested in a repository would still be cached; this test needs one that is not.
  const inside = spawnSync('git', ['-C', root, 'rev-parse', '--show-toplevel'], { windowsHide: true });
  if (inside.status === 0) return context.skip('the temp folder is inside a git repository');
  const scan = countedMaintainabilityScan(root);
  const before = counts();
  assert.equal((await scan('--json')).stdout, '1');
  assert.equal((await scan('--json')).stdout, '2');
  assert.deepEqual(delta(before), { hits: 0, misses: 0, bypasses: 2 });
});

test('a run that exits 2 for skipped files is not stored', async (context) => {
  isolateCache(context);
  const root = createTempDirectory('loadwise-scan-cache-skipped-', os.tmpdir());
  context.after(() => removeTempDirectory(root));
  fs.writeFileSync(path.join(root, 'broken.ts'), 'export const broken = ;');
  fs.writeFileSync(path.join(root, 'tsconfig.json'), '{"compilerOptions":{"strict":true},"files":["broken.ts"]}');
  assert.equal(spawnSync('git', ['init', '--quiet'], { cwd: root }).status, 0);
  const args = ['perf', '-p', 'tsconfig.json', '--json', '--engine', 'js'];
  const first = await runChecker(args, root);
  assert.equal(first.code, 2);
  const before = { ...stats };
  await runChecker(args, root);
  assert.equal(stats.hits, before.hits);
  assert.equal(stats.misses, before.misses + 1);
});

test('editing a gitignored loadwise.config.json misses the cache', async (context) => {
  isolateCache(context);
  const root = project(context);
  fs.writeFileSync(path.join(root, '.gitignore'), 'loadwise.config.json\nloadwise-baseline.json\n');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify({ rules: {} }));
  const scan = countedMaintainabilityScan(root);
  assert.equal((await scan('--json')).stdout, '1');
  const before = counts();
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify({ ignore: ['math.ts'] }));
  assert.equal((await scan('--json')).stdout, '2');
  assert.deepEqual(delta(before), { hits: 0, misses: 1, bypasses: 0 });
});

test('editing a gitignored loadwise.config.jsonc misses the cache', async (context) => {
  isolateCache(context);
  const root = project(context);
  fs.writeFileSync(path.join(root, '.gitignore'), 'loadwise.config.jsonc\n');
  fs.writeFileSync(path.join(root, 'loadwise.config.jsonc'), '{ "rules": {} } // no rules yet');
  const scan = countedMaintainabilityScan(root);
  assert.equal((await scan('--json')).stdout, '1');
  const before = counts();
  fs.writeFileSync(path.join(root, 'loadwise.config.jsonc'), '{ "ignore": ["math.ts"] } // skip the duplicate');
  assert.equal((await scan('--json')).stdout, '2');
  assert.deepEqual(delta(before), { hits: 0, misses: 1, bypasses: 0 });
});

test('a launch-folder loadwise.config.jsonc is keyed like loadwise.config.json', async (context) => {
  isolateCache(context);
  const { grand, launch, insideRepository } = nestedLaunchProject(context);
  if (insideRepository) return context.skip('the temp folder is inside a git repository');
  const base = path.join(grand, 'base.json');
  fs.writeFileSync(base, JSON.stringify({ ignore: ['first-rule'] }));
  fs.writeFileSync(path.join(launch, 'loadwise.config.jsonc'), '{ "extends": "../base.json" } // shared policy');
  let executions = 0;
  const scan = () =>
    cachedRun(['perf', '-p', 'app'], launch, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  await scan();
  await scan();
  assert.equal(executions, 1);
  fs.writeFileSync(base, JSON.stringify({ ignore: ['second-rule'] }));
  await scan();
  assert.equal(executions, 2, 'editing the config the JSONC file inherits misses');
});

test('changing an external inherited policy invalidates implicit and explicit config cache entries', async (context) => {
  isolateCache(context);
  const root = project(context);
  const policyRoot = createTempDirectory('loadwise-parent-policy-', path.dirname(root));
  context.after(() => removeTempDirectory(policyRoot));
  const parent = path.join(policyRoot, 'shared.json');
  const child = JSON.stringify({ extends: path.relative(root, parent) });
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), child);
  fs.writeFileSync(path.join(root, 'selected.json'), child);
  fs.writeFileSync(parent, '{"checkers":["perf"]}');
  let executions = 0;
  const implicit = ['perf', '--json'];
  const explicit = ['perf', '--json', '--loadwise-config', 'selected.json'];
  const run = (args: string[]) =>
    cachedRun(args, root, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  assert.equal((await run(implicit)).stdout, '1');
  assert.equal((await run(explicit)).stdout, '2');
  assert.equal((await run(implicit)).stdout, '1');
  assert.equal((await run(explicit)).stdout, '2');
  fs.writeFileSync(parent, '{"checkers":["rel"]}');
  assert.equal((await run(implicit)).stdout, '3');
  assert.equal((await run(explicit)).stdout, '4');
});

test('an explicitly named config outside the repository still invalidates the scan', async (context) => {
  isolateCache(context);
  const root = project(context);
  const external = project(context, { git: false });
  const config = path.join(external, 'custom.json');
  fs.writeFileSync(path.join(external, 'extra.ts'), 'export {};\n');
  fs.writeFileSync(config, '{"files":["math.ts"]}');
  const scan = () => runChecker(['perf', `--project=${config}`, '--json', '--engine', 'js'], root);

  const before = counts();
  const initial = await scan();
  assert.equal(JSON.parse(initial.stdout).scannedFiles, 1);
  assert.deepEqual(await scan(), initial);

  fs.writeFileSync(config, '{"files":["math.ts","extra.ts"]}');
  const updated = await scan();
  assert.equal(JSON.parse(updated.stdout).scannedFiles, 2);
  // The checked sources sit beside the config, outside the repository, so no report is stored to replay.
  assert.deepEqual(delta(before), { hits: 0, misses: 3, bypasses: 0 });
});

test('an explicitly selected linked config tracks its target contents and removal', async (context) => {
  isolateCache(context);
  const root = project(context);
  const external = project(context, { git: false });
  const config = path.join(external, 'policy.json');
  fs.writeFileSync(config, '{}');
  const selected = path.join(root, 'selected.json');
  try {
    fs.symlinkSync(config, selected, 'file');
  } catch (error) {
    if (!(error instanceof Error && 'code' in error && error.code === 'EPERM' && process.platform === 'win32')) {
      throw error;
    }
    return context.skip('Creating a file symlink needs Windows developer mode or symlink privileges.');
  }
  const scan = () => runChecker(['maint', '.', '--loadwise-config=selected.json', '--json'], root);
  const initial = await scan();
  assert.ok(JSON.parse(initial.stdout).findings.length > 0);
  const before = counts();
  assert.deepEqual(await scan(), initial);
  fs.writeFileSync(config, '{"ignore":["math.ts"]}');
  assert.equal(JSON.parse((await scan()).stdout).findings.length, 0);
  fs.unlinkSync(config);
  const missing = await scan();
  assert.equal(missing.code, 2);
  assert.match(missing.stderr, /Cannot find config file .*selected\.json/);
  assert.deepEqual(await scan(), missing);
  assert.deepEqual(delta(before), { hits: 1, misses: 1, bypasses: 2 });

  fs.writeFileSync(config, '{}');
  assert.deepEqual(await scan(), initial);
  assert.deepEqual(delta(before), { hits: 2, misses: 1, bypasses: 2 });
});

test('parent invocations refresh a selected subproject when its ignored Loadwise config changes', async (context) => {
  isolateCache(context);
  const root = project(context);
  const nested = path.join(root, 'selected');
  const sibling = path.join(root, 'other');
  fs.mkdirSync(nested);
  fs.mkdirSync(sibling);
  fs.writeFileSync(path.join(nested, 'package.json'), '{}');
  fs.writeFileSync(path.join(nested, 'math.ts'), duplicatedSource);
  fs.writeFileSync(path.join(root, '.gitignore'), 'loadwise.config.json\n');
  const config = path.join(nested, 'loadwise.config.json');
  const scan = async () => JSON.parse((await runChecker(['maint', 'selected', '--json'], root)).stdout).findings.length;
  const before = counts();
  const original = await scan();
  assert.ok(original > 0);
  assert.equal(await scan(), original);
  fs.writeFileSync(config, '{"ignore":["math.ts"]}');
  assert.equal(await scan(), 0);
  fs.writeFileSync(path.join(sibling, 'loadwise.config.json'), '{}');
  assert.equal(await scan(), 0);
  fs.writeFileSync(config, '{}');
  assert.equal(await scan(), original);
  fs.unlinkSync(config);
  assert.equal(await scan(), original);
  assert.deepEqual(delta(before), { hits: 3, misses: 3, bypasses: 0 });
});

test('an outer scan bypasses the cache when Git lists an embedded repository', async (context) => {
  isolateCache(context);
  const root = project(context);
  // An examples folder is never inferred as a nested project, so its config leaves its sources unchecked.
  const nested = path.join(root, 'examples');
  const config = path.join(nested, 'tsconfig.json');
  fs.mkdirSync(nested);
  const setupGit = (cwd: string, args: string[]) => {
    const result = spawnSync('git', args, { cwd, encoding: 'utf8', windowsHide: true });
    assert.equal(result.status, 0, result.stderr);
    return result.stdout;
  };
  setupGit(nested, ['init', '-q']);
  fs.writeFileSync(path.join(nested, '.gitignore'), 'tsconfig.json\n');
  fs.writeFileSync(path.join(nested, 'read.ts'), 'export const value = 1;\n');
  assert.ok(setupGit(root, ['ls-files', '--others', '--exclude-standard', '-z']).split('\0').includes('examples/'));

  const scan = () => runChecker(['perf', '-p', '.', '--json', '--engine', 'js'], root);
  const before = counts();
  const initial = await scan();
  assert.equal(initial.code, 0, initial.stdout + initial.stderr);
  assert.equal(JSON.parse(initial.stdout).scannedFiles, 2);

  fs.writeFileSync(config, '{}');
  const configured = await scan();
  assert.equal(configured.code, 0, configured.stdout + configured.stderr);
  assert.equal(JSON.parse(configured.stdout).scannedFiles, 1);
  assert.deepEqual(delta(before), { hits: 0, misses: 0, bypasses: 2 });
});

test('declared workspace scans cache normal packages and bypass ignored embedded repositories', async (context) => {
  isolateCache(context);
  const root = project(context);
  const workspaceRoot = path.join(root, 'workspace');
  const nested = path.join(workspaceRoot, 'embedded');
  const config = path.join(nested, 'src', 'tsconfig.json');
  fs.mkdirSync(path.dirname(config), { recursive: true });
  fs.writeFileSync(path.join(workspaceRoot, 'package.json'), '{"workspaces":["embedded"]}');
  fs.writeFileSync(path.join(nested, 'package.json'), '{"name":"embedded"}');
  fs.writeFileSync(path.join(nested, '.gitignore'), 'tsconfig.json\n');
  fs.writeFileSync(path.join(nested, 'index.ts'), 'export const entry = 1;\n');
  fs.writeFileSync(path.join(nested, 'src', 'read.ts'), 'export const value = 1;\n');

  const scan = () => runChecker(['perf', '-p', 'workspace', '--json', '--engine', 'js'], root);
  const beforeNormal = counts();
  const normal = await scan();
  assert.equal(normal.code, 0, normal.stdout + normal.stderr);
  assert.equal(JSON.parse(normal.stdout).scannedFiles, 2);
  assert.deepEqual(await scan(), normal);
  assert.deepEqual(delta(beforeNormal), { hits: 1, misses: 1, bypasses: 0 });

  assert.equal(spawnSync('git', ['init', '-q'], { cwd: nested, windowsHide: true }).status, 0);
  fs.writeFileSync(path.join(root, '.gitignore'), '/workspace/embedded/\n');
  const beforeEmbedded = counts();
  const initial = await scan();
  assert.equal(initial.code, 0, initial.stdout + initial.stderr);
  assert.equal(JSON.parse(initial.stdout).scannedFiles, 2);

  fs.writeFileSync(config, '{}');
  const configured = await scan();
  assert.equal(configured.code, 0, configured.stdout + configured.stderr);
  assert.equal(JSON.parse(configured.stdout).scannedFiles, 1);
  assert.deepEqual(delta(beforeEmbedded), { hits: 0, misses: 0, bypasses: 2 });
});

for (const [manifestName, declaring] of [
  ['pnpm-workspace.yaml', (member: string) => `packages:\n  - ${member}\n`],
  ['lerna.json', (member: string) => JSON.stringify({ packages: [member] })],
] as const) {
  test(`changing or removing a gitignored ${manifestName} invalidates the workspace scan`, async (context) => {
    isolateCache(context);
    const root = project(context);
    const workspaceRoot = path.join(root, 'workspace');
    const manifest = path.join(workspaceRoot, manifestName);
    for (const member of ['one', 'two']) {
      fs.mkdirSync(path.join(workspaceRoot, member), { recursive: true });
      fs.writeFileSync(path.join(workspaceRoot, member, 'package.json'), JSON.stringify({ name: member }));
    }
    fs.writeFileSync(path.join(root, '.gitignore'), `workspace/${manifestName}\n`);
    // Reports the discovered members, so a replayed report is distinguishable from a fresh one.
    const scan = async () => {
      const run = await cachedRun(['perf', '-p', 'workspace', '--json'], root, async () => {
        const members = discoverWorkspaces(workspaceRoot).withoutConfig.map(({ name }) => name);
        return { code: 0, stdout: members.join(), stderr: '' };
      });
      return run.stdout;
    };

    const before = counts();
    fs.writeFileSync(manifest, declaring('one'));
    assert.equal(await scan(), 'one');
    assert.equal(await scan(), 'one');
    fs.writeFileSync(manifest, declaring('two'));
    assert.equal(await scan(), 'two');
    fs.unlinkSync(manifest);
    assert.equal(await scan(), '');
    fs.writeFileSync(manifest, declaring('one'));
    assert.equal(await scan(), 'one');
    assert.deepEqual(delta(before), { hits: 2, misses: 3, bypasses: 0 });
  });
}

for (const configName of ['tsconfig.json', 'jsconfig.json']) {
  test(`adding or removing a gitignored nested ${configName} invalidates configless coverage`, async (context) => {
    isolateCache(context);
    const root = project(context);
    // An examples folder is never inferred as a nested project, so its config leaves its sources unchecked.
    const nestedConfig = path.join(root, 'examples', configName);
    fs.writeFileSync(path.join(root, 'math.ts'), 'export {};\n');
    // node-sync-fs-in-async is hidden by default; the test is about configless coverage.
    fs.writeFileSync(
      path.join(root, 'loadwise.config.json'),
      JSON.stringify({ rules: { 'node-sync-fs-in-async': 'error' } }),
    );
    fs.writeFileSync(path.join(root, '.gitignore'), `examples/${configName}\n`);
    fs.mkdirSync(path.join(root, 'examples'));
    fs.writeFileSync(
      path.join(root, 'examples', 'read.ts'),
      "import fs from 'node:fs'; export async function load(file: string) { return fs.readFileSync(file); }\n",
    );
    fs.writeFileSync(nestedConfig, '{}');
    const scan = () => runChecker(['perf', '-p', '.', '--json', '--engine', 'js'], root);

    const before = counts();
    const initial = await scan();
    assert.equal(initial.code, 0, initial.stdout + initial.stderr);
    assert.equal(JSON.parse(initial.stdout).scannedFiles, 1);
    assert.deepEqual(await scan(), initial);

    fs.unlinkSync(nestedConfig);
    const unconfigured = await scan();
    assert.equal(JSON.parse(unconfigured.stdout).scannedFiles, 2);
    assert.equal(unconfigured.code, 1, unconfigured.stdout + unconfigured.stderr);
    assert.ok(
      JSON.parse(unconfigured.stdout).findings.some(({ file }: { file: string }) => file === 'examples/read.ts'),
    );
    assert.deepEqual(await scan(), unconfigured);

    fs.writeFileSync(nestedConfig, '{}');
    assert.deepEqual(await scan(), initial);
    // Recreating the entry changes the directory stamp. The refreshed result must then be reusable.
    assert.deepEqual(delta(before), { hits: 2, misses: 3, bypasses: 0 });
    assert.deepEqual(await scan(), initial);
    fs.writeFileSync(nestedConfig, '{"compilerOptions":{"strict":true}}');
    assert.deepEqual(await scan(), initial);
    assert.deepEqual(delta(before), { hits: 3, misses: 4, bypasses: 0 });
  });
}

test('a nested tsconfig base outside Git invalidates a cached accessibility report', async (context) => {
  isolateCache(context);
  const shared = project(context, { git: false });
  const root = path.join(shared, 'caller');
  fs.mkdirSync(root);
  spawnSync('git', ['init', '-q'], { cwd: root, windowsHide: true });
  fs.writeFileSync(path.join(root, 'tsconfig.json'), JSON.stringify({ extends: '../base.json' }));
  fs.writeFileSync(path.join(shared, 'base.json'), JSON.stringify({ extends: ['./inputs.json'] }));
  fs.writeFileSync(path.join(root, 'good.tsx'), 'export const icon = <img alt="Icon" src="icon" />;');
  fs.writeFileSync(path.join(root, 'bad.tsx'), 'export const icon = <img src="icon" />;');
  const selectFile = (name: string) =>
    fs.writeFileSync(
      path.join(shared, 'inputs.json'),
      JSON.stringify({
        compilerOptions: { jsx: 'preserve' },
        files: ['caller/' + name],
      }),
    );
  const scan = () => runChecker(['a11y', '-p', '.', '--json'], root);

  selectFile('good.tsx');
  const before = counts();
  const clean = await scan();
  assert.equal(clean.code, 0, clean.stderr);
  assert.deepEqual(JSON.parse(clean.stdout).findings, []);
  assert.deepEqual(await scan(), clean);
  selectFile('bad.tsx');
  const changed = await scan();
  assert.equal(JSON.parse(changed.stdout).findings[0]?.ruleId, 'a11y-img-missing-alt', changed.stderr);
  assert.deepEqual(delta(before), { hits: 1, misses: 2, bypasses: 0 });
  process.env.LOADWISE_NO_CACHE = '1';
  try {
    assert.deepEqual(await scan(), changed);
  } finally {
    delete process.env.LOADWISE_NO_CACHE;
  }
});

test('invalidates cached reports when an ignored config in the selected subproject changes', async (context) => {
  isolateCache(context);
  const root = project(context);
  fs.writeFileSync(path.join(root, '.gitignore'), 'loadwise.config.json\n');
  const nested = path.join(root, 'nested');
  const neighbour = path.join(root, 'neighbour');
  fs.mkdirSync(nested, { recursive: true });
  fs.mkdirSync(neighbour, { recursive: true });
  fs.writeFileSync(path.join(nested, 'package.json'), JSON.stringify({ name: 'nested', private: true }));
  fs.writeFileSync(
    path.join(nested, 'orders.ts'),
    [
      'export function processOrders(a: boolean, b: boolean, c: boolean, d: boolean, e: boolean) {',
      '  if (a) {',
      '    if (b) {',
      '      if (c) {',
      '        if (d) {',
      '          if (e) {',
      '            return 1;',
      '          }',
      '        }',
      '      }',
      '    }',
      '  }',
      '  return 0;',
      '}',
      '',
    ].join('\n'),
  );
  fs.writeFileSync(path.join(neighbour, 'package.json'), JSON.stringify({ name: 'neighbour', private: true }));
  fs.writeFileSync(path.join(neighbour, 'loadwise.config.json'), JSON.stringify({ ignore: ['ignored.ts'] }));
  const nestedConfig = path.join(nested, 'loadwise.config.json');
  fs.writeFileSync(nestedConfig, JSON.stringify({ ignore: [] }));

  const scan = () => runChecker(['maint', nested, '--json'], root);
  const before = counts();

  const initial = await scan();
  assert.equal(initial.code, 0, initial.stderr);
  assert.equal(JSON.parse(initial.stdout).findings.length, 1);
  assert.deepEqual(await scan(), initial);

  fs.writeFileSync(path.join(neighbour, 'loadwise.config.json'), JSON.stringify({ ignore: ['other.ts'] }));
  assert.deepEqual(await scan(), initial);

  fs.writeFileSync(nestedConfig, JSON.stringify({ ignore: ['orders.ts'] }));
  const ignored = await scan();
  assert.equal(ignored.code, 0, ignored.stderr);
  assert.equal(JSON.parse(ignored.stdout).findings.length, 0);
  assert.deepEqual(await scan(), ignored);

  fs.unlinkSync(nestedConfig);
  const removed = await scan();
  assert.equal(removed.code, 0, removed.stderr);
  assert.equal(JSON.parse(removed.stdout).findings.length, 1);

  fs.writeFileSync(nestedConfig, JSON.stringify({ ignore: ['orders.ts'] }));
  const readded = await scan();
  assert.equal(readded.code, 0, readded.stderr);
  assert.equal(JSON.parse(readded.stdout).findings.length, 0);
  assert.deepEqual(delta(before), { hits: 4, misses: 3, bypasses: 0 });
});

test('workspacePackagesAround discovers sibling packages from a Lerna root without package.json', async (context) => {
  const { workspacePackagesAround } = await import('../../../lib/shared/workspaces.js');
  const root = project(context);
  const monorepo = path.join(root, 'lerna-only');
  fs.mkdirSync(path.join(monorepo, 'packages', 'lib'), { recursive: true });
  fs.mkdirSync(path.join(monorepo, 'packages', 'app'), { recursive: true });
  fs.writeFileSync(path.join(monorepo, 'lerna.json'), JSON.stringify({ packages: ['packages/*'] }));
  fs.writeFileSync(path.join(monorepo, 'packages', 'lib', 'package.json'), JSON.stringify({ name: '@acme/lib' }));
  fs.writeFileSync(path.join(monorepo, 'packages', 'app', 'package.json'), JSON.stringify({ name: '@acme/app' }));

  const found = workspacePackagesAround(path.join(monorepo, 'packages', 'app'));
  assert.equal(found.get('@acme/lib'), path.join(monorepo, 'packages', 'lib'));
  assert.equal(found.get('@acme/app'), path.join(monorepo, 'packages', 'app'));
});

test('cache diagnostics distinguish a warm replay, fresh execution and bypass without reshaping the report', async (context) => {
  const cacheRoot = isolateCache(context);
  const root = project(context);
  const debug = context.mock.method(console, 'error', () => {});
  const cachePath = path.join(cacheRoot, 'scan-results');
  process.env.LOADWISE_SCAN_CACHE_ROOT = cacheRoot;
  let executions = 0;
  const scan = () =>
    cachedRun(['perf', '--json'], root, async () => {
      executions++;
      return { code: 0, stdout: '{"findings":[]}', stderr: '' };
    });
  const first = await scan();
  assert.equal(debug.mock.callCount(), 0);

  process.env.LOADWISE_SCAN_CACHE_DEBUG = '1';
  assert.deepEqual(await scan(), first);
  assert.equal(executions, 1);
  assert.match(String(debug.mock.calls[0].arguments[0]), /scan cache hit for perf/);
  assert.ok(String(debug.mock.calls[0].arguments[0]).includes(JSON.stringify(cachePath)));

  fs.appendFileSync(path.join(root, 'math.ts'), '\nexport const helper = 2;\n');
  assert.deepEqual(await scan(), first);
  assert.equal(executions, 2);
  assert.match(String(debug.mock.calls[1].arguments[0]), /scan cache miss for perf/);

  process.env.LOADWISE_NO_CACHE = '1';
  assert.deepEqual(await scan(), first);
  assert.equal(executions, 3);
  assert.match(String(debug.mock.calls[2].arguments[0]), /scan cache bypass for perf.*LOADWISE_NO_CACHE/);
});

test('scan cache retention applies least-recent reuse across projects and isolates separately configured roots', async (context) => {
  const isolated = isolateCache(context);
  const firstRoot = path.join(isolated, 'first');
  const secondRoot = path.join(isolated, 'second');
  const results = path.join(firstRoot, 'scan-results');
  fs.mkdirSync(results, { recursive: true, mode: 0o700 });
  fs.writeFileSync(path.join(firstRoot, 'advisories.json'), 'advisories');
  fs.writeFileSync(path.join(results, 'notes.json'), 'notes');

  process.env.LOADWISE_SCAN_CACHE_ROOT = firstRoot;
  process.env.LOADWISE_SCAN_CACHE_MAX_ENTRIES = '2';
  const projects = [project(context), project(context), project(context)];
  let executions = 0;
  const scan = (directory: string) =>
    cachedRun(['perf', '--json'], directory, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  assert.equal((await scan(projects[0])).stdout, '1');
  assert.equal((await scan(projects[1])).stdout, '2');
  const old = new Date(0);
  for (const entry of fs.readdirSync(results)) fs.utimesSync(path.join(results, entry), old, old);
  assert.equal((await scan(projects[0])).stdout, '1');
  assert.equal((await scan(projects[2])).stdout, '3');
  assert.equal(fs.readdirSync(results).length, 3);
  assert.equal((await scan(projects[0])).stdout, '1');
  assert.equal((await scan(projects[1])).stdout, '4');
  assert.equal(fs.readFileSync(path.join(firstRoot, 'advisories.json'), 'utf8'), 'advisories');
  assert.equal(fs.readFileSync(path.join(results, 'notes.json'), 'utf8'), 'notes');

  process.env.LOADWISE_SCAN_CACHE_ROOT = secondRoot;
  assert.equal((await scan(projects[0])).stdout, '5');
  assert.equal(fs.readdirSync(path.join(secondRoot, 'scan-results')).length, 1);
});

test('an unignored cache root inside the project stays warm while ordinary project inputs still invalidate it', async (context) => {
  isolateCache(context);
  const root = project(context);
  const cacheRoot = path.join(root, 'local-cache');
  process.env.LOADWISE_SCAN_CACHE_ROOT = cacheRoot;
  let executions = 0;
  const scan = () =>
    cachedRun(['perf', '--json'], root, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  assert.equal((await scan()).stdout, '1');
  assert.equal((await scan()).stdout, '1');
  fs.appendFileSync(path.join(root, 'math.ts'), '\nexport const updated = 2;\n');
  assert.equal((await scan()).stdout, '2');
  fs.writeFileSync(path.join(cacheRoot, 'scan-results', 'note.json'), '{}');
  assert.equal((await scan()).stdout, '3');
  assert.equal((await scan()).stdout, '3');
  const tracked = path.join(cacheRoot, 'scan-results', 'a'.repeat(64) + '.json');
  fs.writeFileSync(tracked, '{}');
  const stage = spawnSync('git', ['add', '--', tracked], { cwd: root, encoding: 'utf8', windowsHide: true });
  assert.equal(stage.status, 0, stage.stderr);
  assert.equal((await scan()).stdout, '4');
});

test('a linked scan-results directory bypasses the cache without writing to its target', async (context) => {
  const isolated = isolateCache(context);
  const cacheRoot = path.join(isolated, 'cache');
  const external = path.join(isolated, 'untouched');
  fs.mkdirSync(cacheRoot);
  fs.mkdirSync(external);
  fs.symlinkSync(external, path.join(cacheRoot, 'scan-results'), 'junction');
  process.env.LOADWISE_SCAN_CACHE_ROOT = cacheRoot;
  const root = project(context);
  const before = counts();
  const result = await cachedRun(['perf', '--json'], root, async () => ({ code: 0, stdout: 'fresh', stderr: '' }));
  assert.equal(result.stdout, 'fresh');
  assert.deepEqual(delta(before), { hits: 0, misses: 0, bypasses: 1 });
  assert.deepEqual(fs.readdirSync(external), []);
});

test('a hard-linked cache entry is neither replayed nor changed', async (context) => {
  const isolated = isolateCache(context);
  const cacheRoot = path.join(isolated, 'cache');
  const results = path.join(cacheRoot, 'scan-results');
  process.env.LOADWISE_SCAN_CACHE_ROOT = cacheRoot;
  const root = project(context);
  let executions = 0;
  const scan = () =>
    cachedRun(['perf', '--json'], root, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  assert.equal((await scan()).stdout, '1');
  const entry = path.join(results, fs.readdirSync(results)[0]);
  const retained = path.join(isolated, 'retained.json');
  const original = fs.readFileSync(entry, 'utf8');
  fs.renameSync(entry, retained);
  fs.linkSync(retained, entry);
  const old = new Date(0);
  fs.utimesSync(retained, old, old);
  assert.equal((await scan()).stdout, '2');
  assert.equal(fs.readFileSync(retained, 'utf8'), original);
  assert.equal(fs.statSync(retained).mtimeMs, old.getTime());
});

test('a cache entry with a missing or wrong header is replaced by the next run', async (context) => {
  const isolated = isolateCache(context);
  const cacheRoot = path.join(isolated, 'cache');
  const results = path.join(cacheRoot, 'scan-results');
  process.env.LOADWISE_SCAN_CACHE_ROOT = cacheRoot;
  const root = project(context);
  let executions = 0;
  const scan = () =>
    cachedRun(['perf', '--json'], root, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  assert.equal((await scan()).stdout, '1');
  const entry = path.join(results, fs.readdirSync(results)[0]);
  for (const damaged of ['', '{"kind":"other"}']) {
    fs.writeFileSync(entry, damaged);
    const before = counts();
    const rerun = (await scan()).stdout;
    assert.equal((await scan()).stdout, rerun);
    assert.deepEqual(delta(before), { hits: 1, misses: 1, bypasses: 0 });
  }
});

test(
  'a read-only Windows cache file still serves a validated hit',
  { skip: process.platform !== 'win32' },
  async (context) => {
    const isolated = isolateCache(context);
    const cacheRoot = path.join(isolated, 'cache');
    process.env.LOADWISE_SCAN_CACHE_ROOT = cacheRoot;
    const root = project(context);
    let executions = 0;
    const scan = () =>
      cachedRun(['perf', '--json'], root, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
    assert.equal((await scan()).stdout, '1');
    const results = path.join(cacheRoot, 'scan-results');
    const entry = path.join(results, fs.readdirSync(results)[0]);
    fs.chmodSync(entry, 0o400);
    try {
      assert.equal((await scan()).stdout, '1');
    } finally {
      fs.chmodSync(entry, 0o600);
    }
  },
);

test('a valid cache entry stays a hit when its timestamp cannot be updated', async (context) => {
  isolateCache(context);
  const root = project(context);
  let executions = 0;
  const scan = () =>
    cachedRun(['perf', '--json'], root, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  assert.equal((await scan()).stdout, '1');
  // A read-only cache mount rejects the timestamp update.
  context.mock.method(fs, 'futimesSync', () => {
    throw Object.assign(new Error('read-only file system'), { code: 'EROFS' });
  });
  const before = counts();
  assert.equal((await scan()).stdout, '1');
  assert.deepEqual(delta(before), { hits: 1, misses: 0, bypasses: 0 });
});

test('retention leaves tracked cache records and unrelated report-shaped files untouched', async (context) => {
  isolateCache(context);
  const root = project(context);
  const cacheRoot = path.join(root, 'local-cache');
  const results = path.join(cacheRoot, 'scan-results');
  process.env.LOADWISE_SCAN_CACHE_ROOT = cacheRoot;
  process.env.LOADWISE_SCAN_CACHE_MAX_ENTRIES = '1';
  let executions = 0;
  const scan = () =>
    cachedRun(['perf', '--json'], root, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  assert.equal((await scan()).stdout, '1');
  const tracked = path.join(results, fs.readdirSync(results)[0]);
  const trackedContents = fs.readFileSync(tracked, 'utf8');
  const add = spawnSync('git', ['add', '--', tracked], { cwd: root, encoding: 'utf8', windowsHide: true });
  assert.equal(add.status, 0, add.stderr);

  const ordinary = path.join(results, 'a'.repeat(64) + '.json');
  const ordinaryContents = JSON.stringify({ code: 0, stdout: 'notes', stderr: '' });
  fs.writeFileSync(ordinary, ordinaryContents, { mode: 0o600 });
  const old = new Date(0);
  fs.utimesSync(tracked, old, old);
  fs.utimesSync(ordinary, old, old);

  assert.equal((await scan()).stdout, '2');
  fs.appendFileSync(path.join(root, 'math.ts'), '\nexport const updated = 2;\n');
  assert.equal((await scan()).stdout, '3');
  assert.equal(fs.readFileSync(tracked, 'utf8'), trackedContents);
  assert.equal(fs.readFileSync(ordinary, 'utf8'), ordinaryContents);
  assert.equal(fs.readdirSync(results).length, 3);
  assert.equal((await scan()).stdout, '3');

  fs.writeFileSync(ordinary, ordinaryContents + '\n');
  assert.equal((await scan()).stdout, '4');
});

test('a writable shared custom root bypasses the cache on ownership-aware platforms', async (context) => {
  if (!process.getuid) return context.skip('File ACLs are platform-specific.');
  const isolated = isolateCache(context);
  const cacheRoot = path.join(isolated, 'shared');
  fs.mkdirSync(cacheRoot);
  fs.chmodSync(cacheRoot, 0o777);
  process.env.LOADWISE_SCAN_CACHE_ROOT = cacheRoot;
  const root = project(context);
  const before = counts();
  await cachedRun(['perf', '--json'], root, async () => ({ code: 0, stdout: 'fresh', stderr: '' }));
  assert.deepEqual(delta(before), { hits: 0, misses: 0, bypasses: 1 });
  assert.deepEqual(fs.readdirSync(cacheRoot), []);
});

test('a group-writable ancestor turns the cache off with one note naming that folder', async (context) => {
  if (!process.getuid) return context.skip('File ACLs are platform-specific.');
  resetCoverageNotes();
  context.after(resetCoverageNotes);
  const isolated = isolateCache(context);
  const shared = path.join(isolated, 'shared');
  fs.mkdirSync(shared);
  fs.chmodSync(shared, 0o775);
  process.env.LOADWISE_SCAN_CACHE_ROOT = path.join(shared, 'cache');
  const root = project(context);
  const notes = context.mock.method(console, 'error', () => {});
  const scan = (command: string) =>
    cachedRun([command, '--json'], root, async () => ({ code: 0, stdout: 'fresh', stderr: '' }));
  process.env.LOADWISE_EDITOR_SCAN = '1';
  context.after(() => delete process.env.LOADWISE_EDITOR_SCAN);
  await scan('perf');
  delete process.env.LOADWISE_EDITOR_SCAN;
  await scan('check');
  assert.equal(notes.mock.callCount(), 0);
  const before = counts();
  await scan('perf');
  await scan('rel');
  assert.deepEqual(delta(before), { hits: 0, misses: 0, bypasses: 2 });
  assert.equal(notes.mock.callCount(), 1);
  const note = String(notes.mock.calls[0].arguments[0]);
  assert.match(note, /^Note: the scan cache is off because /);
  assert.ok(note.includes(JSON.stringify(shared)));
});

test('replaying an unchanged scan does not reread staged text files and a dirty file still invalidates', async (context) => {
  isolateCache(context);
  const root = fs.realpathSync.native(project(context));
  const notes = path.join(root, 'notes');
  fs.mkdirSync(notes);
  for (let index = 0; index < 20; index++) fs.writeFileSync(path.join(notes, `note-${index}.txt`), `note ${index}\n`);
  const stage = spawnSync('git', ['add', '--', '.'], { cwd: root, encoding: 'utf8', windowsHide: true });
  assert.equal(stage.status, 0, stage.stderr);
  let executions = 0;
  const run = () =>
    cachedRun(['sec', '--json'], root, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  assert.equal((await run()).stdout, '1');
  const reads = context.mock.method(fs, 'readFileSync');
  const noteReads = () =>
    reads.mock.calls.filter(
      ({ arguments: [filename] }) => typeof filename === 'string' && path.dirname(path.resolve(filename)) === notes,
    ).length;
  assert.equal((await run()).stdout, '1');
  assert.equal(noteReads(), 0);
  const target = path.join(notes, 'note-3.txt');
  fs.writeFileSync(target, 'note changed\n');
  assert.equal((await run()).stdout, '2');
  assert.equal(noteReads(), 1);
});

test('files with a content-changing Git filter are hashed from disk while plain staged files keep the blob path', async (context) => {
  isolateCache(context);
  const root = fs.realpathSync.native(project(context));
  const runGit = (...gitArgs: string[]) => {
    const run = spawnSync('git', gitArgs, { cwd: root, encoding: 'utf8', windowsHide: true });
    assert.equal(run.status, 0, run.stderr);
  };
  // The clean filter maps every version to one blob, so edits never change the index or diff-files.
  const filterDirectory = createTempDirectory('loadwise-scan-cache-filter-', os.tmpdir());
  context.after(() => removeTempDirectory(filterDirectory));
  const filterScript = path.join(filterDirectory, 'clean.cjs');
  fs.writeFileSync(filterScript, "process.stdin.resume();process.stdin.on('end',()=>process.stdout.write('stable'));");
  runGit('config', 'filter.strip.clean', `node "${filterScript.replaceAll('\\', '/')}"`);
  fs.writeFileSync(path.join(root, '.gitattributes'), 'filtered.txt filter=strip\n');
  const filtered = path.join(root, 'filtered.txt');
  const plain = path.join(root, 'plain.txt');
  fs.writeFileSync(filtered, 'one\n');
  fs.writeFileSync(plain, 'plain\n');
  runGit('add', '--', '.');
  let executions = 0;
  const run = () =>
    cachedRun(['sec', '--json'], root, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  assert.equal((await run()).stdout, '1');
  const reads = context.mock.method(fs, 'readFileSync');
  const readsOf = (target: string) =>
    reads.mock.calls.filter(
      ({ arguments: [filename] }) => typeof filename === 'string' && path.resolve(filename) === target,
    ).length;
  assert.equal((await run()).stdout, '1');
  assert.ok(readsOf(filtered) > 0, 'the filtered file is read from disk');
  assert.equal(readsOf(plain), 0, 'the plain file keeps the blob id path');
  fs.writeFileSync(filtered, 'two\n');
  assert.equal((await run()).stdout, '2');
});

test('a text-attribute file with a bare CR is hashed from disk so a line-ending-only edit changes the cache key', async (context) => {
  isolateCache(context);
  const root = fs.realpathSync.native(project(context));
  const runGit = (...gitArgs: string[]) => {
    const run = spawnSync('git', gitArgs, { cwd: root, encoding: 'utf8', windowsHide: true });
    assert.equal(run.status, 0, run.stderr);
  };
  runGit('config', 'core.autocrlf', 'false');
  fs.writeFileSync(path.join(root, '.gitattributes'), 'mixed.txt text\n');
  const mixed = path.join(root, 'mixed.txt');
  fs.writeFileSync(mixed, 'a\rb\n');
  runGit('add', '--', '.');
  let executions = 0;
  const run = () =>
    cachedRun(['sec', '--json'], root, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  assert.equal((await run()).stdout, '1');
  assert.equal((await run()).stdout, '1');
  fs.writeFileSync(mixed, 'a\rb\r\n');
  // Normalization maps the CRLF edit back to the indexed blob, so a refresh leaves diff-files reporting it clean.
  runGit('status', '--short');
  assert.equal((await run()).stdout, '2');
});

test('a project scanned from a folder outside any repository replays and still sees edits', async (context) => {
  isolateCache(context);
  const outer = createTempDirectory('loadwise-scan-cache-outer-', os.tmpdir());
  context.after(() => removeTempDirectory(outer));
  const root = path.join(outer, 'app');
  fs.mkdirSync(root);
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  fs.writeFileSync(path.join(root, 'math.ts'), duplicatedSource);
  spawnSync('git', ['init', '-q'], { cwd: root, windowsHide: true });
  let executions = 0;
  const scan = (args: string[]) =>
    cachedRun(args, outer, async (recordFingerprint) => {
      recordFingerprint?.(rulePackFingerprint(loadConfig({ directory: root })?.declarativeRules));
      return { code: 0, stdout: String(++executions), stderr: '' };
    });

  for (const args of [
    ['perf', '-p', 'app'],
    ['maint', 'app'],
  ]) {
    const before = executions;
    const first = await scan(args);
    assert.equal((await scan(args)).stdout, first.stdout, `${args[0]} replays an unchanged project`);
    assert.equal(executions, before + 1);
  }

  fs.appendFileSync(path.join(root, 'math.ts'), '\nexport const edited = 1;\n');
  const afterEdit = executions;
  await scan(['perf', '-p', 'app']);
  assert.equal(executions, afterEdit + 1, 'a source edit misses');

  // A config in the launch folder can apply to the scan, so changing it misses too.
  fs.writeFileSync(path.join(outer, 'loadwise.config.json'), JSON.stringify({ ignore: ['some-rule'] }));
  await scan(['perf', '-p', 'app']);
  assert.equal(executions, afterEdit + 2, 'a launch-folder config change misses');
  await scan(['perf', '-p', 'app']);
  assert.equal(executions, afterEdit + 2);
});

function launchFolderProject(context: TestContext) {
  const outer = createTempDirectory('loadwise-scan-cache-outer-', os.tmpdir());
  context.after(() => removeTempDirectory(outer));
  const root = path.join(outer, 'app');
  fs.mkdirSync(root);
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  fs.writeFileSync(path.join(root, 'math.ts'), duplicatedSource);
  spawnSync('git', ['init', '-q'], { cwd: root, windowsHide: true });
  return { outer, root };
}

test('a report that read a source outside the repository is not stored', async (context) => {
  isolateCache(context);
  const { outer, root } = launchFolderProject(context);
  if (spawnSync('git', ['-C', outer, 'rev-parse'], { windowsHide: true }).status === 0)
    return context.skip('the temp folder is inside a git repository');
  let executions = 0;
  let readsOutside = true;
  const scan = () =>
    cachedRun(['perf', '-p', 'app'], outer, async (_recordFingerprint, sourceWatch) => {
      assert.equal(path.resolve(sourceWatch?.topLevel ?? ''), fs.realpathSync.native(root));
      if (readsOutside) sourceWatch?.onOutsideSource();
      return { code: 0, stdout: String(++executions), stderr: '' };
    });
  await scan();
  await scan();
  assert.equal(executions, 2, 'an outside read leaves nothing to replay');
  readsOutside = false;
  await scan();
  await scan();
  assert.equal(executions, 3, 'a report confined to the repository is stored');
});

async function outsideImportStaysUncached(context: TestContext, engine: 'js' | 'native') {
  isolateCache(context);
  const { outer, root } = launchFolderProject(context);
  if (spawnSync('git', ['-C', outer, 'rev-parse'], { windowsHide: true }).status === 0)
    return context.skip('the temp folder is inside a git repository');
  fs.mkdirSync(path.join(outer, 'shared'));
  fs.writeFileSync(path.join(outer, 'shared', 'util.ts'), 'export function helper() { return 1; }\n');
  fs.writeFileSync(
    path.join(root, 'index.ts'),
    "import { helper } from '../shared/util';\nexport const value = helper();\n",
  );
  fs.writeFileSync(path.join(root, 'tsconfig.json'), JSON.stringify({ files: ['index.ts', 'math.ts'] }));
  const args = ['perf', '-p', 'app', '--json', '--engine', engine];
  const before = counts();
  const first = await runChecker(args, outer);
  assert.ok([0, 1].includes(first.code), first.stderr);
  await runChecker(args, outer);
  assert.deepEqual(delta(before), { hits: 0, misses: 2, bypasses: 0 });

  // Without the outside import the same scan replays.
  fs.writeFileSync(path.join(root, 'index.ts'), 'export const value = 1;\n');
  const afterEdit = counts();
  await runChecker(args, outer);
  await runChecker(args, outer);
  assert.deepEqual(delta(afterEdit), { hits: 1, misses: 1, bypasses: 0 });
}

test('an import of a file outside the repository keeps a launch-folder scan uncached end to end', (context) =>
  outsideImportStaysUncached(context, 'js'));

// The TypeScript 7 native compiler reads the disk itself, so its program's files are checked instead of its reads.
test(
  'a native scan importing a file outside the repository stays uncached end to end',
  { skip: nativeSkip },
  (context) => outsideImportStaysUncached(context, 'native'),
);

test('a file added to an outside folder that the tsconfig includes is not replayed over', async (context) => {
  isolateCache(context);
  const { outer, root } = launchFolderProject(context);
  if (spawnSync('git', ['-C', outer, 'rev-parse'], { windowsHide: true }).status === 0)
    return context.skip('the temp folder is inside a git repository');
  fs.mkdirSync(path.join(outer, 'shared'));
  fs.writeFileSync(path.join(root, 'tsconfig.json'), JSON.stringify({ include: ['*.ts', '../shared/**/*.ts'] }));
  // Watching reads in Node sees the JavaScript engine's folder listing; the native compiler lists folders itself.
  const args = ['perf', '-p', 'app', '--json', '--engine', 'js'];
  await runChecker(args, outer);
  await runChecker(args, outer);
  // A declaration file added there can change the types every scanned file is checked with.
  fs.writeFileSync(path.join(outer, 'shared', 'globals.d.ts'), 'declare global { var limit: number; }\nexport {};\n');
  const before = counts();
  await runChecker(args, outer);
  assert.equal(delta(before).hits, 0);
});

test('a hoisted install between the repository and the launch folder invalidates the scan', async (context) => {
  isolateCache(context);
  const { outer } = launchFolderProject(context);
  if (spawnSync('git', ['-C', outer, 'rev-parse'], { windowsHide: true }).status === 0)
    return context.skip('the temp folder is inside a git repository');
  let executions = 0;
  const scan = () =>
    cachedRun(['perf', '-p', 'app'], outer, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  await scan();
  await scan();
  assert.equal(executions, 1);
  fs.mkdirSync(path.join(outer, 'node_modules'));
  fs.writeFileSync(path.join(outer, 'node_modules', '.package-lock.json'), '{}');
  await scan();
  assert.equal(executions, 2, 'an outer install misses');
  await scan();
  assert.equal(executions, 2);
  fs.writeFileSync(path.join(outer, 'node_modules', '.package-lock.json'), '{"lockfileVersion":3}');
  await scan();
  assert.equal(executions, 3, 'rewriting the outer install misses');
});

test('a CRLF checkout of an LF blob keeps the blob path and its line-ending class still keys the scan', async (context) => {
  isolateCache(context);
  const root = fs.realpathSync.native(project(context));
  const runGit = (...gitArgs: string[]) => {
    const run = spawnSync('git', gitArgs, { cwd: root, encoding: 'utf8', windowsHide: true });
    assert.equal(run.status, 0, run.stderr);
    return run.stdout;
  };
  // A global attributes file (such as `*.txt -text`) would stop the normalization this test relies on.
  runGit('config', 'core.attributesFile', path.join(root, '.git', 'no-global-attributes'));
  runGit('config', 'core.autocrlf', 'true');
  const converted = path.join(root, 'converted.txt');
  fs.writeFileSync(converted, 'a\r\nb\r\n');
  runGit('add', '--', '.');
  assert.match(runGit('ls-files', '--eol', '--', 'converted.txt'), /^i\/lf\s+w\/crlf\s/);
  let executions = 0;
  const run = () =>
    cachedRun(['sec', '--json'], root, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  assert.equal((await run()).stdout, '1');
  const reads = context.mock.method(fs, 'readFileSync');
  const readsOf = () =>
    reads.mock.calls.filter(
      ({ arguments: [filename] }) => typeof filename === 'string' && path.resolve(filename) === converted,
    ).length;
  assert.equal((await run()).stdout, '1');
  assert.equal(readsOf(), 0, 'the CRLF checkout is identified by its blob and line-ending class');
  // Both spellings clean to the same blob, so Git calls each unmodified, yet the bytes the checkers read differ.
  fs.writeFileSync(converted, 'a\nb\n');
  runGit('status', '--short');
  assert.equal((await run()).stdout, '2');
  fs.writeFileSync(converted, 'a\r\nb\r\n');
  runGit('status', '--short');
  assert.equal((await run()).stdout, '1');
});

// A repository at grand/launch/app, so installs above the launch folder and configs beside it can change.
function nestedLaunchProject(context: TestContext) {
  const grand = createTempDirectory('loadwise-scan-cache-grand-', os.tmpdir());
  context.after(() => removeTempDirectory(grand));
  const launch = path.join(grand, 'launch');
  const root = path.join(launch, 'app');
  fs.mkdirSync(root, { recursive: true });
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  fs.writeFileSync(path.join(root, 'math.ts'), duplicatedSource);
  spawnSync('git', ['init', '-q'], { cwd: root, windowsHide: true });
  const insideRepository = spawnSync('git', ['-C', grand, 'rev-parse'], { windowsHide: true }).status === 0;
  return { grand, launch, root, insideRepository };
}

test('an install in any folder above the repository invalidates the scan', async (context) => {
  isolateCache(context);
  const { grand, launch, root, insideRepository } = nestedLaunchProject(context);
  if (insideRepository) return context.skip('the temp folder is inside a git repository');
  let executions = 0;
  const scan = (args: string[], cwd: string) =>
    cachedRun(args, cwd, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  const fromRepository = () => scan(['perf'], root);
  const fromLaunchFolder = () => scan(['perf', '-p', 'app'], launch);
  await fromRepository();
  await fromLaunchFolder();
  await fromRepository();
  await fromLaunchFolder();
  assert.equal(executions, 2);
  // Node and TypeScript resolve packages from every ancestor of the scanned files, past the launch folder too.
  fs.mkdirSync(path.join(grand, 'node_modules'));
  fs.writeFileSync(path.join(grand, 'node_modules', '.package-lock.json'), '{}');
  await fromRepository();
  assert.equal(executions, 3, 'an install above a repository scanned from inside it misses');
  await fromLaunchFolder();
  assert.equal(executions, 4, 'an install above the launch folder misses');
  await fromRepository();
  await fromLaunchFolder();
  assert.equal(executions, 4);
  // A manifest above the repository sets the module format TypeScript resolves the scanned files with.
  fs.writeFileSync(path.join(grand, 'package.json'), '{"type":"module"}');
  await fromRepository();
  assert.equal(executions, 5, 'a manifest above the repository misses');
  await fromRepository();
  assert.equal(executions, 5);
});

test('a launch-folder config follows its extends chain outside the folder', async (context) => {
  isolateCache(context);
  const { grand, launch, insideRepository } = nestedLaunchProject(context);
  if (insideRepository) return context.skip('the temp folder is inside a git repository');
  const base = path.join(grand, 'base.json');
  fs.writeFileSync(base, JSON.stringify({ ignore: ['first-rule'] }));
  fs.writeFileSync(path.join(launch, 'loadwise.config.json'), JSON.stringify({ extends: '../base.json' }));
  let executions = 0;
  const scan = () =>
    cachedRun(['perf', '-p', 'app'], launch, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  await scan();
  await scan();
  assert.equal(executions, 1);
  fs.writeFileSync(base, JSON.stringify({ ignore: ['second-rule'] }));
  await scan();
  assert.equal(executions, 2, 'editing the inherited config misses');
});

function linkOrSkip(context: TestContext, target: string, link: string, type: 'file' | 'junction'): boolean {
  try {
    fs.symlinkSync(target, link, type);
    return true;
  } catch (error) {
    if (!(error instanceof Error && 'code' in error && error.code === 'EPERM' && process.platform === 'win32')) {
      throw error;
    }
    context.skip('Creating a file symlink needs Windows developer mode or symlink privileges.');
    return false;
  }
}

test('a source read through a link to a folder outside the repository is never replayed', async (context) => {
  isolateCache(context);
  const root = project(context);
  const external = project(context, { git: false });
  const util = path.join(external, 'util.ts');
  fs.writeFileSync(util, 'export function helper() { return 1; }\n');
  if (!linkOrSkip(context, external, path.join(root, 'shared'), 'junction')) return;
  fs.writeFileSync(
    path.join(root, 'index.ts'),
    "import { helper } from './shared/util';\nexport const value = helper();\n",
  );
  fs.writeFileSync(path.join(root, 'tsconfig.json'), JSON.stringify({ files: ['index.ts', 'math.ts'] }));
  const cleanScan = async (args: string[]) => {
    process.env.LOADWISE_NO_CACHE = '1';
    try {
      return await runChecker(args, root);
    } finally {
      delete process.env.LOADWISE_NO_CACHE;
    }
  };
  for (const ignored of [false, true]) {
    // An ignored link is missing from the Git listing, so only the checker's own reads can reveal it.
    if (ignored) fs.writeFileSync(path.join(root, '.gitignore'), 'shared\n');
    for (const args of [
      ['perf', '--json', '--engine', 'js'],
      ['maint', '.', '--json'],
      ['sec', '--json'],
    ]) {
      fs.writeFileSync(util, 'export function helper() { return 1; }\n');
      const first = await runChecker(args, root);
      assert.ok([0, 1].includes(first.code), first.stderr);
      // Duplicating math.ts through the link changes the maintainability findings.
      fs.writeFileSync(util, `${duplicatedSource}\nexport function helper() { return 1; }\n`);
      const label = `${args[0]} through ${ignored ? 'an ignored' : 'a listed'} link`;
      const beforeEdit = counts();
      const cached = await runChecker(args, root);
      // Every checker reads a listed link's target, so its edit must never replay, even when the report is unchanged.
      // Behind an ignored link only TypeScript still follows index.ts's import; the other checkers never read the
      // target, so replaying their report is exact, as the clean-scan comparison below confirms.
      if (!ignored || args[0] === 'perf') assert.equal(delta(beforeEdit).hits, 0, label);
      assert.deepEqual(cached, await cleanScan(args), label);
    }
  }
});

test('a listed file link keys the scan by its target contents', async (context) => {
  isolateCache(context);
  const root = project(context);
  const external = project(context, { git: false });
  const target = path.join(external, 'util.ts');
  const link = path.join(root, 'util.ts');
  // The link dangles at first, so its target appearing must miss as well.
  if (!linkOrSkip(context, target, link, 'file')) return;
  let executions = 0;
  let keyedFiles: readonly string[] = [];
  const scan = () =>
    cachedRun(['perf'], root, async (_recordFingerprint, sourceWatch) => {
      keyedFiles = sourceWatch?.keyedFiles ?? [];
      return { code: 0, stdout: String(++executions), stderr: '' };
    });
  await scan();
  await scan();
  assert.equal(executions, 1);
  fs.writeFileSync(target, 'export const value = 1;\n');
  await scan();
  assert.equal(executions, 2, 'the target appearing misses');
  // The child may read the outside target directly, since the key holds its contents. Folders compare by real
  // path: Git names the repository by its long name, while the temp folder may be a Windows short name.
  const realFolder = (file: string) => path.join(fs.realpathSync.native(path.dirname(file)), path.basename(file));
  assert.ok(keyedFiles.map(realFolder).includes(realFolder(link)), keyedFiles.join(', '));
  fs.writeFileSync(target, 'export const value = 2;\n');
  await scan();
  assert.equal(executions, 3, 'editing the link target misses');
});

test('an unreadable folder above the repository bypasses the cache instead of failing the scan', async (context) => {
  isolateCache(context);
  const root = project(context);
  const blocked = path.join(fs.realpathSync.native(path.dirname(root)), 'package.json');
  const statSync = fs.statSync;
  context.mock.method(fs, 'statSync', (...call: Parameters<typeof fs.statSync>) => {
    if (path.resolve(String(call[0])) === blocked)
      throw Object.assign(new Error('EACCES: permission denied'), { code: 'EACCES' });
    return Reflect.apply(statSync, fs, call);
  });
  const before = counts();
  const result = await cachedRun(['perf'], root, async () => ({ code: 0, stdout: 'ran', stderr: '' }));
  assert.equal(result.stdout, 'ran');
  assert.deepEqual(delta(before), { hits: 0, misses: 0, bypasses: 1 });
});

test('an unreadable .git entry above a launch folder bypasses the cache instead of failing the scan', async (context) => {
  isolateCache(context);
  const { outer } = launchFolderProject(context);
  if (spawnSync('git', ['-C', outer, 'rev-parse'], { windowsHide: true }).status === 0)
    return context.skip('the temp folder is inside a git repository');
  const blocked = path.join(outer, '.git');
  const lstatSync = fs.lstatSync;
  context.mock.method(fs, 'lstatSync', (...call: Parameters<typeof fs.lstatSync>) => {
    if (path.resolve(String(call[0])) === blocked)
      throw Object.assign(new Error('EACCES: permission denied'), { code: 'EACCES' });
    return Reflect.apply(lstatSync, fs, call);
  });
  const before = counts();
  const result = await cachedRun(['maint', 'app'], outer, async () => ({ code: 0, stdout: 'ran', stderr: '' }));
  assert.equal(result.stdout, 'ran');
  assert.deepEqual(delta(before), { hits: 0, misses: 0, bypasses: 1 });
});

test('a looping project path from a launch folder bypasses the cache instead of failing the scan', async (context) => {
  isolateCache(context);
  const { outer } = launchFolderProject(context);
  if (spawnSync('git', ['-C', outer, 'rev-parse'], { windowsHide: true }).status === 0)
    return context.skip('the temp folder is inside a git repository');
  const looping = path.join(outer, 'loop');
  const statSync = fs.statSync;
  context.mock.method(fs, 'statSync', (...call: Parameters<typeof fs.statSync>) => {
    if (path.resolve(String(call[0])) === looping)
      throw Object.assign(new Error('ELOOP: too many symbolic links'), { code: 'ELOOP' });
    return Reflect.apply(statSync, fs, call);
  });
  const before = counts();
  const result = await cachedRun(['perf', '-p', 'loop'], outer, async () => ({ code: 0, stdout: 'ran', stderr: '' }));
  assert.equal(result.stdout, 'ran');
  assert.deepEqual(delta(before), { hits: 0, misses: 0, bypasses: 1 });
});

// `check` runs perf with the reliability and security rules, whose offline lockfile lookup probes every folder above
// the project; a fixture one folder below the temp root is the one that sees those probes.
test("check's perf run caches in a project without a lockfile, and a lockfile above it misses", async (context) => {
  isolateCache(context);
  const { outer, root } = launchFolderProject(context);
  fs.writeFileSync(path.join(root, 'tsconfig.json'), JSON.stringify({ files: ['math.ts'] }));
  const args = ['perf', '-p', '.', '--with', 'rel,sec', '--json'];
  const before = counts();
  const first = await runChecker(args, root);
  assert.ok([0, 1].includes(first.code), first.stderr);
  await runChecker(args, root);
  assert.deepEqual(delta(before), { hits: 1, misses: 1, bypasses: 0 });
  fs.writeFileSync(path.join(outer, 'yarn.lock'), '');
  const afterLockfile = counts();
  await runChecker(args, root);
  assert.deepEqual(delta(afterLockfile), { hits: 0, misses: 1, bypasses: 0 });
});

test('an ignored lockfile or registry setting in the repository, and the user registry settings, key the scan', async (context) => {
  isolateCache(context);
  const root = project(context);
  const userConfig = path.join(project(context, { git: false }), 'user.npmrc');
  const saved = Object.entries({
    NPM_CONFIG_USERCONFIG: process.env.NPM_CONFIG_USERCONFIG,
    npm_config_registry: process.env.npm_config_registry,
  });
  process.env.NPM_CONFIG_USERCONFIG = userConfig;
  context.after(() => {
    for (const [name, value] of saved) {
      if (value === undefined) delete process.env[name];
      else process.env[name] = value;
    }
  });
  fs.writeFileSync(path.join(root, '.gitignore'), 'package-lock.json\n.npmrc\n');
  fs.writeFileSync(path.join(root, 'package-lock.json'), '{"lockfileVersion":3}\n');
  let executions = 0;
  const scan = () => cachedRun(['sec'], root, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  await scan();
  await scan();
  assert.equal(executions, 1);
  const edits = [
    () => fs.writeFileSync(path.join(root, 'package-lock.json'), '{"lockfileVersion":3,"packages":{}}\n'),
    () => fs.writeFileSync(path.join(root, '.npmrc'), 'registry=https://registry.example/\n'),
    () => fs.writeFileSync(userConfig, 'registry=https://registry.example/\n'),
    // The Deno lockfile check reads the lowercase spelling npm sets for scripts.
    () => (process.env.npm_config_registry = 'https://registry.example/'),
  ];
  for (const [index, edit] of edits.entries()) {
    edit();
    await scan();
    assert.equal(executions, index + 2, `edit ${index}`);
  }
  // The checks resolve a relative user config from each lockfile's folder, which the key cannot name.
  process.env.NPM_CONFIG_USERCONFIG = 'user.npmrc';
  const before = counts();
  await scan();
  await scan();
  assert.deepEqual(delta(before), { hits: 0, misses: 0, bypasses: 2 });
});

test('a nested install that is no workspace keys the scan, and so does creating one', async (context) => {
  isolateCache(context);
  const root = project(context);
  fs.writeFileSync(path.join(root, '.gitignore'), 'node_modules/\n');
  fs.mkdirSync(path.join(root, 'tools'));
  fs.writeFileSync(
    path.join(root, 'tools', 'build.ts'),
    "import dependency from 'dependency';\nexport { dependency };\n",
  );
  let executions = 0;
  const scan = () => cachedRun(['perf'], root, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  await scan();
  await scan();
  assert.equal(executions, 1);
  const install = path.join(root, 'tools', 'node_modules');
  fs.mkdirSync(path.join(install, 'dependency'), { recursive: true });
  fs.writeFileSync(path.join(install, '.package-lock.json'), '{"lockfileVersion":3}\n');
  await scan();
  assert.equal(executions, 2, 'creating the install');
  fs.writeFileSync(path.join(install, '.package-lock.json'), '{"lockfileVersion":3,"packages":{}}\n');
  await scan();
  assert.equal(executions, 3, 'reinstalling');
});

test('links that stay inside the repository are not handed to the checker', async (context) => {
  isolateCache(context);
  const root = project(context);
  fs.writeFileSync(path.join(root, 'LICENSE.md'), 'license\n');
  if (!linkOrSkip(context, path.join(root, 'LICENSE.md'), path.join(root, 'linked-0.md'), 'file')) return;
  for (let index = 1; index < 2000; index++)
    fs.symlinkSync('LICENSE.md', path.join(root, `linked-${index}.md`), 'file');
  let executions = 0;
  let keyedFiles: readonly string[] = [];
  const scan = () =>
    cachedRun(['perf'], root, async (_recordFingerprint, sourceWatch) => {
      keyedFiles = sourceWatch?.keyedFiles ?? [];
      return { code: 0, stdout: String(++executions), stderr: '' };
    });
  await scan();
  await scan();
  assert.equal(executions, 1, 'the scan replays');
  // Git names the repository by its real path, which can differ from the temp folder's spelling on Windows.
  const realRoot = fs.realpathSync.native(root);
  assert.ok(!keyedFiles.some((file) => isPathInsideOrEqual(realRoot, file)), keyedFiles.join(', '));
});

test('more links leaving the repository than one environment variable can list bypass the cache', async (context) => {
  isolateCache(context);
  const root = project(context);
  const target = path.join(project(context, { git: false }), 'LICENSE.md');
  fs.writeFileSync(target, 'license\n');
  if (!linkOrSkip(context, target, path.join(root, 'linked-0.md'), 'file')) return;
  for (let index = 1; index < 2000; index++) fs.symlinkSync(target, path.join(root, `linked-${index}.md`), 'file');
  let executions = 0;
  const scan = () => cachedRun(['perf'], root, async () => ({ code: 0, stdout: String(++executions), stderr: '' }));
  const before = counts();
  await scan();
  await scan();
  // Scanning uncached beats failing to start the checker with an environment it cannot hold.
  assert.equal(executions, 2);
  assert.deepEqual(delta(before), { hits: 0, misses: 0, bypasses: 2 });
});

test('an imported JSON module outside the repository keeps the scan uncached end to end', async (context) => {
  isolateCache(context);
  const { outer, root } = launchFolderProject(context);
  if (spawnSync('git', ['-C', outer, 'rev-parse'], { windowsHide: true }).status === 0)
    return context.skip('the temp folder is inside a git repository');
  fs.mkdirSync(path.join(outer, 'shared'));
  fs.writeFileSync(path.join(outer, 'shared', 'data.json'), '{"limit": 1}\n');
  fs.writeFileSync(
    path.join(root, 'index.ts'),
    "import data from '../shared/data.json';\nexport const value = data.limit;\n",
  );
  fs.writeFileSync(
    path.join(root, 'tsconfig.json'),
    JSON.stringify({ compilerOptions: { resolveJsonModule: true, esModuleInterop: true }, files: ['index.ts'] }),
  );
  const args = ['perf', '-p', 'app', '--json', '--engine', 'js'];
  const before = counts();
  const first = await runChecker(args, outer);
  assert.ok([0, 1].includes(first.code), first.stderr);
  await runChecker(args, outer);
  assert.deepEqual(delta(before), { hits: 0, misses: 2, bypasses: 0 });
});

function watchedReadSignals(
  repository: string,
  keyedFiles: string[],
  read: string,
  file: string,
  seen?: Map<string, string>,
) {
  const watch = sourceWatchSpawn({ topLevel: repository, keyedFiles, onOutsideSource() {} });
  return new Promise<boolean>((resolve, reject) => {
    const child = spawn(process.execPath, [...watch.execArgv, '--input-type=module', '-e', read, file], {
      env: { ...process.env, ...watch.env },
      stdio: ['ignore', 'ignore', 'inherit', 'ipc'],
      windowsHide: true,
    });
    let outside = false;
    child.on('message', (message) => {
      outside ||= isOutsideSourceSignal(message);
      if (seen && !collectObservations(message, seen)) reject(new Error('Inconsistent read observations'));
    });
    child.on('error', reject);
    child.on('exit', (code) => (code === 0 ? resolve(outside) : reject(new Error('Read probe exited with ' + code))));
  });
}

const syncRead = "import fs from 'node:fs'; fs.readFileSync(process.argv[1]);";

test('probing a directory tracks its identity while a later listing also tracks membership', async (context) => {
  const repository = fs.realpathSync.native(project(context, { git: false }));
  const directory = path.join(repository, 'generated');
  fs.mkdirSync(directory);
  const probe = "import fs from 'node:fs'; fs.existsSync(process.argv[1]);";
  const probes = new Map<string, string>();
  const listings = new Map<string, string>();
  await watchedReadSignals(repository, [], probe, directory, probes);
  await watchedReadSignals(repository, [], probe + ' fs.readdirSync(process.argv[1]);', directory, listings);
  const inputs = (seen: Map<string, string>) => extraInputs(repository, new Set(), seen, Infinity);
  const original = inputs(probes);
  assert.ok(original);
  assert.ok(inputs(listings));
  fs.writeFileSync(path.join(directory, 'new.ts'), '');
  const changed = new Date(Date.now() + 2000);
  fs.utimesSync(directory, changed, changed);
  assert.deepEqual(inputs(probes), original);
  assert.equal(inputs(listings), undefined);
  fs.renameSync(directory, path.join(repository, 'moved'));
  assert.equal(inputs(probes), undefined);
});

test('a marker probe follows a link before resolving a parent segment', async (context) => {
  if (process.platform === 'win32') return context.skip('Windows normalizes parent segments before following links.');
  const repository = fs.realpathSync.native(project(context, { git: false }));
  const inner = path.join(repository, 'actual', 'inner');
  fs.mkdirSync(inner, { recursive: true });
  fs.symlinkSync(inner, path.join(repository, 'linked'), 'dir');
  const marker = path.join(repository, 'actual', 'pyvenv.cfg');
  fs.writeFileSync(marker, '');
  const seen = new Map<string, string>();
  assert.ok(
    await watchedReadSignals(repository, [], syncRead, [repository, 'linked', '..', 'pyvenv.cfg'].join(path.sep), seen),
  );
  assert.ok(seen.has('actual/pyvenv.cfg'));
  fs.unlinkSync(marker);
  assert.equal(extraInputs(repository, new Set(), seen, Infinity), undefined);
});

test('an unkeyed alias into the repository and a directory link probe prevent reuse', async (context) => {
  const repository = project(context, { git: false });
  const external = project(context, { git: false });
  const target = path.join(repository, 'generated');
  fs.mkdirSync(target);
  const inside = path.join(repository, 'linked');
  const outside = path.join(external, 'linked');
  for (const link of [inside, outside]) fs.symlinkSync(target, link, 'junction');
  const probe = "import fs from 'node:fs'; fs.existsSync(process.argv[1]);";
  assert.ok(await watchedReadSignals(repository, [], probe, inside));
  for (const name of ['pyvenv.cfg', 'index.ts']) {
    fs.writeFileSync(path.join(target, name), '');
    assert.ok(await watchedReadSignals(repository, [], syncRead, path.join(outside, name)), name);
  }
});

test(
  'the source watch leaves the Windows compiler pipe connection to its caller',
  { skip: process.platform !== 'win32' },
  async (context) => {
    const repository = project(context, { git: false });
    const pipe = '\\\\.\\pipe\\loadwise-test-' + process.pid;
    let connections = 0;
    const server = net.createServer((client) => {
      connections++;
      client.destroy();
    });
    context.after(() => {
      server.close();
    });
    await new Promise<void>((resolve, reject) => {
      server.once('error', reject);
      server.listen(pipe, resolve);
    });
    const open = "import fs from 'node:fs'; fs.closeSync(fs.openSync(process.argv[1], 'r+'));";
    assert.equal(await watchedReadSignals(repository, [], open, pipe), false);
    assert.equal(connections, 1);
  },
);

test('the source watch reports outside sources read asynchronously', async (context) => {
  const repository = project(context);
  const external = project(context, { git: false });
  const source = path.join(external, 'util.ts');
  fs.writeFileSync(source, 'export const value = 1;\n');
  const reads = [
    "import { readFile } from 'node:fs/promises'; await readFile(process.argv[1]);",
    "import fs from 'node:fs'; await new Promise((done) => fs.readFile(process.argv[1], done));",
  ];
  for (const read of reads) assert.ok(await watchedReadSignals(repository, [], read, source), read);
});

test('the source watch reports outside sources read through a descriptor or a stream', async (context) => {
  const repository = project(context);
  const external = project(context, { git: false });
  const source = path.join(external, 'util.ts');
  fs.writeFileSync(source, 'export const value = 1;\n');
  const reads = [
    "import fs from 'node:fs'; const fd = fs.openSync(process.argv[1]); fs.readSync(fd, Buffer.alloc(8)); fs.closeSync(fd);",
    "import fs from 'node:fs'; await new Promise((done) => fs.open(process.argv[1], (error, fd) => fs.close(fd, done)));",
    "import { open } from 'node:fs/promises'; const handle = await open(process.argv[1], 'r'); await handle.read(); await handle.close();",
    "import fs from 'node:fs'; for await (const chunk of fs.createReadStream(process.argv[1])) void chunk;",
  ];
  for (const read of reads) assert.ok(await watchedReadSignals(repository, [], read, source), read);
  const write = "import fs from 'node:fs'; fs.closeSync(fs.openSync(process.argv[1], 'w'));";
  assert.ok(!(await watchedReadSignals(repository, [], write, path.join(external, 'written.json'))), 'a write');
});

test('the source watch reports outside sources named by URL or Buffer, and probes for missing ones', async (context) => {
  const repository = project(context);
  const external = project(context, { git: false });
  const source = path.join(external, 'util.ts');
  fs.writeFileSync(source, 'export const value = 1;\n');
  const reads = [
    "import fs from 'node:fs'; import { pathToFileURL } from 'node:url'; fs.readFileSync(pathToFileURL(process.argv[1]));",
    "import fs from 'node:fs'; fs.readFileSync(Buffer.from(process.argv[1]));",
  ];
  for (const read of reads) assert.ok(await watchedReadSignals(repository, [], read, source), read);
  // Module resolution only probes an import that does not exist yet; creating it later must not replay.
  const missing = path.join(external, 'later.ts');
  const probes = [
    "import fs from 'node:fs'; fs.statSync(process.argv[1], { throwIfNoEntry: false });",
    "import fs from 'node:fs'; fs.existsSync(process.argv[1]);",
    "import fs from 'node:fs'; await new Promise((done) => fs.lstat(process.argv[1], done));",
    "import fs from 'node:fs'; await new Promise((done) => fs.exists(process.argv[1], done));",
    "import { lstat } from 'node:fs/promises'; await lstat(process.argv[1]).catch(() => undefined);",
  ];
  for (const probe of probes) assert.ok(await watchedReadSignals(repository, [], probe, missing), probe);
  // Nor may the import's folder be missing yet: creating both later must not replay either.
  const inMissingFolder = path.join(external, 'missing-folder', 'later.ts');
  assert.ok(await watchedReadSignals(repository, [], probes[0], inMissingFolder), 'a missing folder');
  // A dangling link inside the repository can gain a target anywhere, so a probe through it has no known place.
  const dangling = path.join(repository, 'shared');
  if (linkOrSkip(context, path.join(external, 'not-yet'), dangling, 'junction')) {
    const throughLink = path.join(dangling, 'util.ts');
    assert.ok(await watchedReadSignals(repository, [], probes[0], throughLink), 'a dangling link');
  }
  const settings = path.join(external, 'settings.jsonc');
  fs.writeFileSync(settings, '{}\n');
  assert.ok(await watchedReadSignals(repository, [], reads[1], settings), 'an outside JSONC file');
  // A root that vanished mid-scan, as a concurrent install can make it, still lets the read finish uncached.
  const vanished = path.join(external, 'removed-repository');
  assert.ok(await watchedReadSignals(vanished, [], reads[1], source), 'a vanished root');
  const inside = "import fs from 'node:fs'; fs.existsSync(process.argv[1]);";
  assert.ok(!(await watchedReadSignals(repository, [], inside, path.join(repository, 'later.ts'))), 'inside');
});

test('the source watch reports listings of outside folders and outside OpenAPI, TOML and SQL reads', async (context) => {
  const repository = project(context);
  const external = project(context, { git: false });
  const listings = [
    "import fs from 'node:fs'; fs.readdirSync(process.argv[1], { withFileTypes: true });",
    "import fs from 'node:fs'; await new Promise((done) => fs.readdir(process.argv[1], done));",
    "import { readdir } from 'node:fs/promises'; await readdir(process.argv[1]);",
    "import fs from 'node:fs'; fs.opendirSync(process.argv[1]).closeSync();",
    "import { opendir } from 'node:fs/promises'; await (await opendir(process.argv[1])).close();",
  ];
  const emptyFolder = path.join(external, 'shared');
  fs.mkdirSync(emptyFolder);
  for (const listing of listings) assert.ok(await watchedReadSignals(repository, [], listing, emptyFolder), listing);
  assert.ok(!(await watchedReadSignals(repository, [], listings[0], repository)), 'the repository');
  for (const name of ['openapi.yaml', 'components.yml', 'migration_lock.toml', 'migration.sql']) {
    fs.writeFileSync(path.join(external, name), '\n');
    assert.ok(await watchedReadSignals(repository, [], syncRead, path.join(external, name)), name);
  }
});

test('the source watch follows a link before a `..` that comes after it', async (context) => {
  if (process.platform === 'win32') return context.skip('Windows drops a `..` by its text before following links.');
  const repository = project(context);
  const external = project(context, { git: false });
  fs.mkdirSync(path.join(external, 'inner'));
  fs.writeFileSync(path.join(external, 'util.ts'), 'export const value = 1;\n');
  fs.symlinkSync(path.join(external, 'inner'), path.join(repository, 'linked'), 'junction');
  // Joined by hand: path.join would drop the `..` by its text and land inside the repository.
  const throughLink = [repository, 'linked', '..', 'util.ts'].join(path.sep);
  assert.ok(await watchedReadSignals(repository, [], syncRead, throughLink));
});

test("on a case-sensitive file system only Loadwise's install itself, not a path in another letter case, counts as Loadwise's", async (context) => {
  if (process.platform === 'win32' || process.platform === 'darwin')
    return context.skip('Windows and macOS match paths in any letter case.');
  const repository = project(context);
  const probe = "import fs from 'node:fs'; fs.existsSync(process.argv[1]);";
  // TypeScript probes its own path with the case swapped; a missing path in another case is still Loadwise's.
  const swapped = path.join(packageRoot, 'package.json').toUpperCase();
  if (!fs.existsSync(swapped)) assert.ok(!(await watchedReadSignals(repository, [], probe, swapped)), 'a probe');
  const otherCase = path.join(path.dirname(packageRoot), path.basename(packageRoot).toUpperCase());
  if (otherCase === packageRoot || fs.existsSync(otherCase)) return context.skip('no free path in another case');
  fs.mkdirSync(otherCase);
  context.after(() => fs.rmSync(otherCase, { recursive: true, force: true }));
  fs.writeFileSync(path.join(otherCase, 'util.ts'), 'export const value = 1;\n');
  assert.ok(await watchedReadSignals(repository, [], syncRead, path.join(otherCase, 'util.ts')), 'an existing file');
});

test("a package beside Loadwise's own in its install does not count as Loadwise's", async (context) => {
  const repository = project(context);
  const ownPackage = path.join(packageRoot, 'node_modules', 'typescript', 'package.json');
  assert.ok(!(await watchedReadSignals(repository, [], syncRead, ownPackage)), 'a dependency of Loadwise');
  // A development tool of Loadwise's checkout stands in for any package that is not one of Loadwise's dependencies.
  const otherPackage = path.join(packageRoot, 'node_modules', 'prettier', 'package.json');
  assert.ok(await watchedReadSignals(repository, [], syncRead, otherPackage), 'another package');
});

test("only the packages Loadwise depends on count as Loadwise's install", (context) => {
  const install = createTempDirectory('loadwise-scan-cache-install-', os.tmpdir());
  context.after(() => removeTempDirectory(install));
  const manifest = (folder: string, dependencies: Record<string, string>) => {
    fs.mkdirSync(folder, { recursive: true });
    fs.writeFileSync(path.join(folder, 'package.json'), JSON.stringify({ dependencies }));
  };
  const modules = path.join(install, 'node_modules');
  manifest(path.join(modules, 'loadwise'), { direct: '1' });
  manifest(path.join(modules, 'direct'), { transitive: '1' });
  manifest(path.join(modules, 'transitive'), {});
  manifest(path.join(modules, 'unrelated'), {});
  const real = (name: string) => fs.realpathSync.native(path.join(modules, name));
  assert.deepEqual(loadwisePackages(real('loadwise')).sort(), [real('direct'), real('transitive')].sort());
  // Replacing a dependency in place changes the key, since its reads are trusted.
  const before = loadwisePackageVersions(real('loadwise'));
  const transitive = path.join(modules, 'transitive', 'package.json');
  fs.writeFileSync(transitive, JSON.stringify({ version: '2.0.0' }));
  const upgraded = loadwisePackageVersions(real('loadwise'));
  assert.notEqual(upgraded, before);
  fs.writeFileSync(path.join(modules, 'unrelated', 'package.json'), JSON.stringify({ version: '9.0.0' }));
  assert.equal(loadwisePackageVersions(real('loadwise')), upgraded, 'an unrelated package leaves it alone');
});

test('the source watch detects external infrastructure and configuration reads', async (context) => {
  const repository = project(context);
  const external = project(context, { git: false });
  for (const name of ['.env.local', 'Dockerfile.dev', 'Jenkinsfile', 'main.tf', 'api.graphql', '.npmrc']) {
    const file = path.join(external, name);
    fs.writeFileSync(file, '\n');
    assert.ok(await watchedReadSignals(repository, [], syncRead, file), name);
  }
});

test('the source watch exempts only outside files the cache key holds', async (context) => {
  const repository = project(context);
  const external = project(context, { git: false });
  const manifest = path.join(external, 'package.json');
  const schema = path.join(external, 'schema.prisma');
  fs.writeFileSync(schema, 'model User { id Int @id }\n');
  assert.ok(await watchedReadSignals(repository, [], syncRead, manifest), 'an unkeyed outside manifest');
  assert.ok(!(await watchedReadSignals(repository, [manifest], syncRead, manifest)), 'a keyed outside manifest');
  assert.ok(await watchedReadSignals(repository, [], syncRead, schema), 'an outside Prisma schema');
  for (const name of ['template.html', 'service.proto']) {
    fs.writeFileSync(path.join(external, name), '\n');
    assert.ok(await watchedReadSignals(repository, [], syncRead, path.join(external, name)), name);
  }
  // Install markers key the repository's node_modules and those above it, not another project's.
  const otherInstall = path.join(external, 'node_modules', 'dependency');
  fs.mkdirSync(otherInstall, { recursive: true });
  fs.writeFileSync(path.join(otherInstall, 'index.d.ts'), 'export {};\n');
  assert.ok(
    await watchedReadSignals(repository, [], syncRead, path.join(otherInstall, 'index.d.ts')),
    'another install',
  );
  const nestedRepository = path.join(external, 'nested');
  fs.mkdirSync(nestedRepository);
  assert.ok(
    !(await watchedReadSignals(nestedRepository, [], syncRead, path.join(otherInstall, 'index.d.ts'))),
    'an install in a folder above the repository',
  );
  assert.ok(
    !(await watchedReadSignals(repository, [], syncRead, path.join(repository, 'math.ts'))),
    'a repository file',
  );
  // A read through a link inside the repository, ignored or under node_modules, resolves to its outside target.
  for (const link of ['linked', path.join('node_modules', 'linked-package')]) {
    fs.mkdirSync(path.dirname(path.join(repository, link)), { recursive: true });
    if (!linkOrSkip(context, external, path.join(repository, link), 'junction')) return;
    assert.ok(await watchedReadSignals(repository, [], syncRead, path.join(repository, link, 'math.ts')), link);
  }
  // A file link resolves too, so an ignored one cannot hide its outside target.
  const fileLink = path.join(repository, 'linked-math.ts');
  if (!linkOrSkip(context, path.join(external, 'math.ts'), fileLink, 'file')) return;
  assert.ok(await watchedReadSignals(repository, [], syncRead, fileLink), 'a file link');
});

test('a named Loadwise config outside the repository is keyed, so reading it still lets the scan replay', async (context) => {
  isolateCache(context);
  const root = project(context);
  const external = project(context, { git: false });
  const config = path.join(external, 'policy.json');
  fs.writeFileSync(config, '{}');
  const scan = () => runChecker(['maint', '.', `--loadwise-config=${config}`, '--json'], root);
  const before = counts();
  const initial = await scan();
  assert.ok(JSON.parse(initial.stdout).findings.length > 0);
  assert.deepEqual(await scan(), initial);
  fs.writeFileSync(config, JSON.stringify({ rules: { [JSON.parse(initial.stdout).findings[0].ruleId]: 'off' } }));
  const edited = await scan();
  assert.notDeepEqual(edited, initial);
  assert.deepEqual(delta(before), { hits: 1, misses: 2, bypasses: 0 });
});
