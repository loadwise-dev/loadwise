import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { verdictsFingerprint } from '../../../lib/shared/agent/remembered-verdicts.js';
import { cachedRun } from '../../../lib/shared/analysis/scan-cache.js';
import {
  isOutsideSourceSignal,
  sourceWatchSpawn,
  type SourceWatch,
} from '../../../lib/shared/analysis/scan-cache-sources.js';
import { forgetReviewOutcomes, saveReviewOutcomes } from '../../../lib/shared/fix/fix-history.js';
import { agentOnlySuffix, reviewFile, storage } from '../../../lib/shared/fix/history-store.js';
import type { ChildRun } from '../../../lib/shared/types/checker-run.js';
import { isolateHistory } from '../history-test-state.js';
import { tempProject } from '../temp-project.js';

isolateHistory();

const finding = { id: 'nested', checker: 'perf', ruleId: 'array-repeated-find', file: 'apps/web/index.ts', line: 1 };
const verdictModule = new URL('../../../lib/shared/agent/remembered-verdicts.js', import.meta.url).href;
const lookup = `
  import fs from 'node:fs';
  const { rememberedVerdicts } = await import(process.argv[1]);
  console.log(rememberedVerdicts(process.cwd())(JSON.parse(process.argv[2])) ?? 'visible');
  if (process.argv[3]) fs.readdirSync(process.argv[3]);
`;

function readVerdict(root: string, watch: SourceWatch, extraListing?: string): Promise<ChildRun> {
  const { execArgv, env } = sourceWatchSpawn(watch);
  const args = [...execArgv, '--input-type=module', '-e', lookup, verdictModule, JSON.stringify(finding)];
  if (extraListing) args.push(extraListing);
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, args, {
      cwd: root,
      env: { ...process.env, ...env },
      stdio: ['ignore', 'pipe', 'pipe', 'ipc'],
      windowsHide: true,
    });
    let stdout = '';
    let stderr = '';
    assert.ok(child.stdout && child.stderr);
    child.stdout.on('data', (chunk) => (stdout += chunk));
    child.stderr.on('data', (chunk) => (stderr += chunk));
    child.on('message', (message) => {
      if (isOutsideSourceSignal(message)) watch.onOutsideSource();
      else watch.onMessage?.(message);
    });
    child.on('error', reject);
    child.on('close', (code) => {
      if (code !== 0) reject(new Error(stderr));
      else resolve({ code, stdout, stderr });
    });
  });
}

function workspace(context: TestContext, legacyPackageHistory = false) {
  const root = tempProject(context, { 'apps/web/package.json': '{}', [finding.file]: 'export const value = 1;' });
  const cache = tempProject(context);
  const saved = ['LOADWISE_NO_CACHE', 'LOADWISE_SCAN_CACHE_ROOT'].map((name) => [name, process.env[name]] as const);
  context.after(() => {
    for (const [name, value] of saved) {
      if (value === undefined) delete process.env[name];
      else process.env[name] = value;
    }
  });
  process.env.LOADWISE_NO_CACHE = '0';
  process.env.LOADWISE_SCAN_CACHE_ROOT = cache;
  if (legacyPackageHistory) storage(path.join(root, 'apps/web'), agentOnlySuffix);
  execFileSync('git', ['init', '-q'], { cwd: root, windowsHide: true });
  const history = storage(root, agentOnlySuffix);
  saveReviewOutcomes(root, [{ ...finding, status: 'intentional', evidence: 'bounded' }]);
  return { root, history };
}

test('a nested package replays the shared agent verdict and message until the verdict is revoked', async (context) => {
  const { root } = workspace(context);
  let executions = 0;
  const run = () =>
    cachedRun(['perf', '--json'], root, async (_fingerprint, watch) => {
      assert.ok(watch);
      executions++;
      return readVerdict(root, watch);
    });
  const first = await run();
  assert.match(first.stdout, /bounded/);
  assert.match(first.stderr, /1 finding hidden by earlier review verdicts/);
  assert.deepEqual(await run(), first);
  assert.equal(executions, 1);
  assert.equal(forgetReviewOutcomes(root, { id: finding.id }), 1);
  const revoked = await run();
  assert.equal(executions, 2);
  assert.equal(revoked.stdout.trim(), 'visible');
  assert.equal(revoked.stderr, '');
});

test('an independent listing of the same agent store still disables report reuse', async (context) => {
  const { root, history } = workspace(context);
  let outside = false;
  await readVerdict(
    root,
    { topLevel: root, keyedFiles: [], onOutsideSource: () => (outside = true) },
    history.directory,
  );
  assert.ok(outside);
});

test('a legacy package verdict store is outside the repository-level fingerprint', async (context) => {
  const { root } = workspace(context, true);
  let outside = false;
  const result = await readVerdict(root, { topLevel: root, keyedFiles: [], onOutsideSource: () => (outside = true) });
  assert.match(result.stdout, /bounded/);
  assert.ok(outside);
});

test('a same-size replacement of a saved verdict invalidates the history fingerprint', (context) => {
  const { root, history } = workspace(context);
  const name = fs.readdirSync(history.directory).find((entry) => reviewFile.test(entry));
  assert.ok(name);
  const receipt = path.join(history.directory, name);
  const originalTime = fs.statSync(receipt).mtime;
  fs.utimesSync(receipt, originalTime, originalTime);
  const before = verdictsFingerprint(root);
  fs.writeFileSync(receipt, fs.readFileSync(receipt, 'utf8').replace('bounded', 'limited'));
  fs.utimesSync(receipt, originalTime, originalTime);
  assert.notEqual(verdictsFingerprint(root), before);
});
