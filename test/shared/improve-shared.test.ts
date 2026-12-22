import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { Readable, Writable } from 'node:stream';
import test from 'node:test';
import type { TestContext } from 'node:test';
import type { MarkerPair } from '../../lib/shared/types/managed-blocks.js';
import { replaceBlocks } from '../../lib/shared/agent/managed-blocks.js';
import { runReviewMcp } from '../../lib/shared/agent/review-mcp.js';
import { writeFileAtomic } from '../../lib/shared/system/atomic-write.js';
import type { BaselineCount, BaselineDocument } from '../../lib/shared/types/baseline.js';
import { isolateHistory } from './history-test-state.js';
import { tempDirectory } from './temp-project.js';

interface ReviewReply {
  id: number;
}

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
isolateHistory();
const blockMarker = '# >>> loadwise pre-commit';

function temporaryDirectory(context: TestContext, prefix: string) {
  const root = tempDirectory(context, prefix);
  return root;
}

function hookRepository(context: TestContext, existingHook: string) {
  const root = temporaryDirectory(context, 'loadwise-improve-hook-');
  spawnSync('git', ['init', '-q'], { cwd: root });
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  const hookFile = path.join(root, '.git', 'hooks', 'pre-commit');
  fs.mkdirSync(path.dirname(hookFile), { recursive: true });
  fs.writeFileSync(hookFile, existingHook);
  const installHook = (...args: string[]) =>
    spawnSync(process.execPath, [bin, 'agent', 'init', ...args], { cwd: root, encoding: 'utf8' });
  return { root, hookFile, installHook };
}

test('the hook block goes before a trailing exit, moves there on reinstall, and --hook off still removes it', (context) => {
  const { hookFile, installHook } = hookRepository(context, '#!/bin/sh\necho other tool\nexit 0\n');
  assert.equal(installHook('--hook', 'block').status, 0);
  const installed = fs.readFileSync(hookFile, 'utf8');
  assert.ok(installed.indexOf(blockMarker) < installed.indexOf('\nexit 0'), installed);
  assert.ok(installed.trimEnd().endsWith('exit 0'));
  if (process.platform !== 'win32') assert.ok(fs.statSync(hookFile).mode & 0o100);

  // An earlier release appended the block after the exit; a reinstall moves it where it runs.
  fs.writeFileSync(
    hookFile,
    installed.replace(/\nexit 0\n$/, '').replace('#!/bin/sh\necho other tool\n', '$&exit 0\n'),
  );
  installHook('--hook', 'warn');
  const moved = fs.readFileSync(hookFile, 'utf8');
  assert.ok(moved.indexOf(blockMarker) < moved.indexOf('\nexit 0'), moved);
  assert.equal(moved.match(/>>> loadwise pre-commit/g)?.length, 1);

  assert.equal(installHook('--hook', 'off').status, 0);
  const removed = fs.readFileSync(hookFile, 'utf8');
  assert.ok(!removed.includes(blockMarker));
  assert.match(removed, /echo other tool\n+exit 0\n$/);
});

test('a hook with an earlier top-level exit keeps the install and warns that the block may not run', (context) => {
  const { hookFile, installHook } = hookRepository(context, '#!/bin/sh\nexit 0\necho unreachable\n');
  const run = installHook('--hook', 'block');
  assert.equal(run.status, 0);
  assert.ok(fs.readFileSync(hookFile, 'utf8').includes(blockMarker));
  assert.match(run.stdout + run.stderr, /may not run/);
  // A conditional exit inside a branch is not a reason to warn.
  const quiet = hookRepository(context, '#!/bin/sh\nif [ -n "$SKIP" ]; then\n  exit 0\nfi\n').installHook('--hook');
  assert.doesNotMatch(quiet.stdout + quiet.stderr, /may not run/);
});

test('a start marker that lost its end marker never takes the user text after it', () => {
  const pairs: MarkerPair[] = [['<!-- start -->', '<!-- end -->']];
  const block = '<!-- start -->\nnew\n<!-- end -->';
  const damaged = '# Notes\n\n<!-- start -->\nold body\n\nUser text that must stay.\n';
  const firstInstall = replaceBlocks(damaged, pairs, block);
  assert.equal(firstInstall, '# Notes\n\n' + block + '\nold body\n\nUser text that must stay.\n');
  // A lone start marker followed later by a complete block: only the marker line goes.
  const appendedLater = damaged + '\n' + block + '\n';
  const reinstalled = replaceBlocks(appendedLater, pairs, block);
  assert.ok(reinstalled);
  assert.ok(reinstalled.includes('User text that must stay.'), reinstalled);
  assert.equal(reinstalled.match(/<!-- start -->/g)?.length, 1);
  const removedBlock = replaceBlocks(appendedLater, pairs);
  assert.ok(removedBlock);
  assert.ok(!removedBlock.includes('<!-- start -->'));
  assert.ok(removedBlock.includes('User text that must stay.'));
});

function readPerformanceFindings(root: string): BaselineCount[] {
  const document: BaselineDocument = JSON.parse(fs.readFileSync(path.join(root, 'loadwise-baseline.json'), 'utf8'));
  const findings = document.pillars.performance?.findings;
  assert.ok(findings);
  return findings;
}

const scanSample = (idName: string) => `export function join(orders: { ${idName}: string }[], users: { id: string }[]) {
  return orders.map((order) => users.find((user) => user.id === order.${idName}));
}
`;

const queryInLoopSample = `import { PrismaClient } from '@prisma/client';
const prisma = new PrismaClient();
export async function load(ids: string[]) {
  for (const id of ids) await prisma.user.findUnique({ where: { id } });
}
`;

const scanRule = 'array-repeated-find';
const queryInLoopRule = 'prisma-query-in-loop';
const scanEntry = [scanRule, 'packages/api/a.ts'];
const webEntry = [scanRule, 'packages/web/b.ts'];
const queryEntry = [queryInLoopRule, 'packages/api/c.ts'];

function writeWorkspaceProject(context: TestContext) {
  const root = temporaryDirectory(context, 'loadwise-improve-baseline-');
  fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify({ workspaces: ['packages/*'] }));
  for (const name of ['api', 'web']) {
    fs.mkdirSync(path.join(root, 'packages', name), { recursive: true });
    fs.writeFileSync(path.join(root, 'packages', name, 'package.json'), JSON.stringify({ name }));
  }
  fs.writeFileSync(path.join(root, 'packages/api/a.ts'), scanSample('userId'));
  fs.writeFileSync(path.join(root, 'packages/web/b.ts'), scanSample('userId'));
  fs.writeFileSync(path.join(root, 'packages/api/c.ts'), queryInLoopSample);
  return root;
}

function writeBaseline(root: string, ...filters: string[]) {
  const args = [bin, 'perf', '-p', '.', '--all-findings', '--write-baseline', ...filters];
  const env = { ...process.env, LOADWISE_AGENT: '0' };
  const run = spawnSync(process.execPath, args, { cwd: root, encoding: 'utf8', env, windowsHide: true });
  assert.equal(run.status, 0, run.stderr);
  const entries = readPerformanceFindings(root);
  return {
    entries: entries.map(({ ruleId, file }) => [ruleId, file]),
    fingerprintOf: (file: string) => entries.find((entry) => entry.file === file)?.fingerprint,
  };
}

test('--write-baseline on a partial scan keeps entries outside the scanned workspaces and filters', (context) => {
  const root = writeWorkspaceProject(context);
  const full = writeBaseline(root);
  assert.deepEqual(full.entries, [scanEntry, webEntry, queryEntry]);

  fs.writeFileSync(path.join(root, 'packages/web/b.ts'), scanSample('buyerId'));
  const workspaceOnly = writeBaseline(root, '--workspace', 'web');
  assert.deepEqual(workspaceOnly.entries, [scanEntry, webEntry, queryEntry]);
  assert.notEqual(workspaceOnly.fingerprintOf('packages/web/b.ts'), full.fingerprintOf('packages/web/b.ts'));

  fs.writeFileSync(path.join(root, 'packages/api/c.ts'), 'export {};\n');
  assert.deepEqual(writeBaseline(root, '--ignore', queryInLoopRule).entries, [scanEntry, webEntry, queryEntry]);
  // A full scan still replaces the whole section.
  assert.deepEqual(writeBaseline(root).entries, [scanEntry, webEntry]);
});

test('--write-baseline with --min-impact keeps entries for rules below the threshold', (context) => {
  const root = writeWorkspaceProject(context);
  writeBaseline(root);
  fs.writeFileSync(path.join(root, 'packages/api/c.ts'), 'export {};\n');
  assert.deepEqual(writeBaseline(root, '--min-impact', 'high').entries, [scanEntry, webEntry]);
});

test('writeFileAtomic replaces through a temporary file and keeps the mode and symlink target', (context) => {
  const root = temporaryDirectory(context, 'loadwise-improve-atomic-');
  const target = path.join(root, 'hook');
  fs.writeFileSync(target, 'old', { mode: 0o755 });
  writeFileAtomic(target, 'new');
  assert.equal(fs.readFileSync(target, 'utf8'), 'new');
  if (process.platform !== 'win32') assert.equal(fs.statSync(target).mode & 0o777, 0o755);
  assert.deepEqual(fs.readdirSync(root), ['hook']);
  const link = path.join(root, 'link');
  try {
    fs.symlinkSync(target, link);
  } catch {
    return;
  }
  writeFileAtomic(link, 'through link');
  assert.ok(fs.lstatSync(link).isSymbolicLink());
  assert.equal(fs.readFileSync(target, 'utf8'), 'through link');
});

test('review-mcp ignores blank and whitespace-only stdin lines', async () => {
  let transcript = '';
  const output = new Writable({
    write(chunk, _encoding, done) {
      transcript += chunk;
      done();
    },
  });
  const ping = JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'ping' });
  const input = Readable.from(['\n', '   \t\n', ping + '\n', '\r\n']);
  assert.equal(await runReviewMcp(process.cwd(), input, output), 0);
  const replies: ReviewReply[] = transcript
    .trimEnd()
    .split('\n')
    .map((line) => JSON.parse(line));
  assert.equal(replies.length, 1);
  assert.equal(replies[0]?.id, 1);
});
