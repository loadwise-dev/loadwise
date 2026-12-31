import assert from 'node:assert/strict';
import { reviewFirstOptInConfig } from '../show-review-first.js';
import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawn, spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import test from 'node:test';
import {
  enableHistory,
  saveReviewOutcomes,
  historyReport,
  readReversalReceipt,
  recordBulk,
} from '../../../lib/shared/fix/fix-history.js';
import { runReverse } from '../../../lib/shared/fix/fix-reverse.js';
import { applyBulkFixes } from '../../../lib/shared/fix.js';
import type { FixChange, Finding } from '../../../lib/shared/types.js';
import type { TestContext } from 'node:test';
import type { FixableFinding } from '../../types/findings.js';
import { isolateHistory } from '../history-test-state.js';
import { collidingFileIds, withFileId } from '../file-id-stats.js';
import { findProjectRoot } from '../../../lib/shared/agent/agent-init.js';
import * as performance from '../../../lib/shared/fix/checker-fix-source.js';
import * as maintainability from '../../../lib/shared/fix/checker-fix-maint.js';
import { safeCollections as example } from './safe-collections.js';
import { tempDirectory, tempProject } from '../temp-project.js';
isolateHistory();

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
const untouched = '// existing unrelated change outside every edited hunk';

test('a fix in a workspace package is recorded in the history that the repository root reads', (context) => {
  const root = tempDirectory(context, 'loadwise-monorepo-history-');
  const app = path.join(root, 'packages', 'app');
  fs.mkdirSync(path.join(root, '.git'));
  fs.mkdirSync(app, { recursive: true });
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  fs.writeFileSync(path.join(app, 'package.json'), '{}');
  fs.writeFileSync(path.join(app, 'existing.txt'), 'updated\n');
  enableHistory(root);
  const finding: FixableFinding = {
    id: 'package-fix',
    file: 'existing.txt',
    line: 1,
    checker: 'perf',
    ruleId: 'test-rule',
    message: 'Update the file',
    fix: { changes: [{ file: 'existing.txt', line: 1, before: 'original', after: 'updated' }] },
  };
  recordBulk(app, { applied: [finding], manual: [], pendingReview: [] });
  for (const directory of [root, app]) {
    const { runs } = historyReport(directory, []);
    assert.deepEqual(
      runs.flatMap(({ applied }) => (applied ?? []).map(({ id }) => id)),
      ['package-fix'],
      directory,
    );
  }
});

test('package history and reversal receipts stay readable after the repository root gains history', (context) => {
  const root = tempDirectory(context, 'loadwise-package-receipts-');
  const app = path.join(root, 'packages', 'app');
  const file = path.join(app, 'existing.txt');
  fs.mkdirSync(app, { recursive: true });
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  fs.writeFileSync(path.join(app, 'package.json'), '{}');
  fs.writeFileSync(file, 'updated\n');
  const result = (id: string, relativeFile: string) => ({
    applied: [
      {
        id,
        checker: 'perf',
        ruleId: 'test-rule',
        message: 'Update the file',
        fix: { changes: [{ file: relativeFile, line: 1, before: 'original', after: 'updated' }] },
      },
    ],
    manual: [],
    pendingReview: [],
  });
  // Without Git the package run is stored under the package's own history, as earlier releases did.
  const reversalId = recordBulk(app, result('package-fix', 'existing.txt'), [
    { file, before: 'original\n', after: 'updated\n' },
  ]);
  assert.ok(reversalId);
  fs.mkdirSync(path.join(root, '.git'));
  enableHistory(root);
  recordBulk(root, result('root-fix', 'packages/app/existing.txt'));
  const { runs } = historyReport(app, []);
  assert.deepEqual(
    runs.flatMap(({ applied }) => (applied ?? []).map(({ id }) => id)),
    ['package-fix', 'root-fix'],
  );
  const preview = spawnSync(process.execPath, [bin, 'fix', '--reverse', reversalId, '--json'], {
    cwd: app,
    encoding: 'utf8',
  });
  assert.equal(preview.status, 0, preview.stderr);
  assert.equal(JSON.parse(preview.stdout).dryRun, true);
  assert.equal(fs.readFileSync(file, 'utf8'), 'updated\n');
});

test('history ignores a dotfiles repository at home and a repository that holds the state folder', (context) => {
  const dotfiles = tempDirectory(context, 'loadwise-dotfiles-');
  const project = path.join(dotfiles, 'project');
  const sibling = path.join(dotfiles, 'sibling');
  fs.mkdirSync(path.join(dotfiles, '.git'));
  for (const directory of [project, sibling]) {
    fs.mkdirSync(directory);
    fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  }
  const home = context.mock.method(os, 'homedir', () => dotfiles);
  enableHistory(project);
  assert.equal(historyReport(project, []).enabled, true);
  assert.equal(historyReport(sibling, []).enabled, false);
  home.mock.restore();

  const variable = process.platform === 'win32' ? 'LOCALAPPDATA' : 'XDG_STATE_HOME';
  const original = process.env[variable];
  context.after(() => {
    if (original === undefined) delete process.env[variable];
    else process.env[variable] = original;
  });
  process.env[variable] = path.join(dotfiles, 'state');
  enableHistory(sibling);
  assert.equal(historyReport(sibling, []).enabled, true);
  assert.equal(historyReport(project, []).enabled, false);
});

test('a recorded inverse is read-only until confirmed and refuses an edited target as a batch', (context) => {
  const root = tempDirectory(context, 'loadwise-reverse-');
  const first = path.join(root, 'first file.html');
  const second = path.join(root, 'second.html');
  const unrelated = path.join(root, 'unrelated.txt');
  const source = '<form>\r\n  <button onclick="save()">Save</button>\r\n</form>';
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  for (const file of [first, second]) fs.writeFileSync(file, source);
  fs.writeFileSync(unrelated, 'committed contents\r\n');
  const git = (...args: string[]) => {
    const result = spawnSync('git', ['-c', 'core.autocrlf=false', ...args], { cwd: root, encoding: 'utf8' });
    assert.equal(result.status, 0, result.stderr);
    return result.stdout;
  };
  git('init', '--quiet');
  git('add', '.');
  git('-c', 'user.name=Test', '-c', 'user.email=test@example.test', 'commit', '--quiet', '-m', 'original files');
  fs.writeFileSync(unrelated, 'staged owner edits\r\n');
  git('add', 'unrelated.txt');
  fs.writeFileSync(unrelated, 'owner edits\r\n');
  const index = git('diff', '--cached', '--binary');
  const state = git('status', '--porcelain');
  const run = (...args: string[]) => spawnSync(process.execPath, [bin, ...args], { cwd: root, encoding: 'utf8' });
  const apply = run('fix', '--all', '--only', 'a11y', '--no-comments', '--no-format', '--record-reversal', '--json');
  assert.equal(apply.status, 0, apply.stderr || apply.stdout);
  const { reversalId } = JSON.parse(apply.stdout);
  assert.match(reversalId, /^[\da-f-]+$/);
  const changed = fs.readFileSync(first, 'utf8');
  assert.notEqual(changed, source);
  assert.equal(fs.readFileSync(second, 'utf8'), changed);

  const preview = run('fix', '--reverse', reversalId, '--json');
  assert.equal(preview.status, 0, preview.stderr);
  assert.equal(JSON.parse(preview.stdout).dryRun, true);
  assert.equal(fs.readFileSync(first, 'utf8'), changed);

  fs.writeFileSync(second, changed + '\r\n<!-- owner edit -->');
  const refused = run('fix', '--reverse', reversalId, '--apply');
  assert.equal(refused.status, 2);
  assert.match(refused.stderr, /changed since/i);
  assert.equal(fs.readFileSync(first, 'utf8'), changed);
  assert.equal(fs.readFileSync(second, 'utf8'), changed + '\r\n<!-- owner edit -->');

  fs.writeFileSync(second, changed);
  const reversed = run('fix', '--reverse', reversalId, '--apply', '--json');
  assert.equal(reversed.status, 0, reversed.stderr);
  assert.equal(JSON.parse(reversed.stdout).dryRun, false);
  for (const file of [first, second]) assert.equal(fs.readFileSync(file, 'utf8'), source);
  assert.equal(fs.readFileSync(unrelated, 'utf8'), 'owner edits\r\n');
  assert.equal(git('diff', '--cached', '--binary'), index);
  assert.equal(git('status', '--porcelain'), state);
  assert.equal(run('fix', '--reverse', reversalId, '--apply').status, 2);
});

test('reversal deletes only a verified generated file and rejects truncated, foreign and legacy receipts', (context) => {
  const root = tempDirectory(context, 'loadwise-reverse-file-');
  const elsewhere = tempDirectory(context, 'loadwise-foreign-reverse-');
  const generated = path.join(root, 'generated file.txt');
  const existing = path.join(root, 'existing.txt');
  const text = 'generated\r\nwithout final newline';
  const original = 'original prefix\r\n';
  const changed = 'updated prefix\r\n';
  for (const directory of [root, elsewhere]) fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  fs.writeFileSync(generated, text);
  fs.writeFileSync(existing, changed);
  const history = enableHistory(root);
  const finding: Finding = {
    id: 'test',
    ruleId: 'test-rule',
    message: 'Captured two changes',
    fix: {
      changes: [
        { file: path.basename(generated), line: 1, before: '', after: text, create: true },
        { file: path.basename(existing), line: 1, before: original, after: changed },
      ],
    },
  };
  const result = { applied: [finding], manual: [], pendingReview: [] };
  const legacy = recordBulk(root, result);
  const reversalId = recordBulk(root, result, [
    { file: generated, before: undefined, after: text },
    { file: existing, before: original, after: changed },
  ]);
  assert.ok(legacy && reversalId);
  const run = (directory: string, id: string, ...args: string[]) =>
    spawnSync(process.execPath, [bin, 'fix', '--reverse', id, ...args], { cwd: directory, encoding: 'utf8' });
  assert.match(run(root, legacy, '--apply').stderr, /legacy receipt/);
  assert.match(run(elsewhere, reversalId, '--apply').stderr, /No unique matching/);
  const receipt = path.join(history, reversalId + '.json');
  const evidence = fs.readFileSync(receipt, 'utf8');
  const broken = JSON.parse(evidence);
  broken.reversal.files.pop();
  fs.writeFileSync(receipt, JSON.stringify(broken));
  assert.equal(run(root, reversalId, '--apply').status, 2);
  assert.equal(fs.readFileSync(generated, 'utf8'), text);
  assert.equal(fs.readFileSync(existing, 'utf8'), changed);
  fs.writeFileSync(receipt, evidence);
  fs.writeFileSync(generated, text + '\r\nextra');
  assert.equal(run(root, reversalId, '--apply').status, 2);
  assert.equal(fs.readFileSync(existing, 'utf8'), changed);
  fs.writeFileSync(generated, text);
  const reversal = run(root, reversalId, '--apply');
  assert.equal(reversal.status, 0, reversal.stderr);
  assert.equal(fs.existsSync(generated), false);
  assert.equal(fs.readFileSync(existing, 'utf8'), original);
});

test('a recorded apply has private recovery evidence before the first project file changes', (context) => {
  const root = tempDirectory(context, 'loadwise-before-write-');
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  const existing = path.join(root, 'existing.txt');
  fs.writeFileSync(existing, 'original\n');
  const directory = enableHistory(root);
  const finding: FixableFinding = {
    id: 'test',
    checker: 'perf',
    ruleId: 'test-rule',
    message: 'Update the file',
    fix: { changes: [{ file: 'existing.txt', line: 1, before: 'original', after: 'updated' }] },
  };
  const rename = fs.renameSync;
  context.mock.method(fs, 'renameSync', (source: string, destination: string) => {
    if (destination === existing) {
      const [receipt] = fs.readdirSync(directory).filter((name) => name.endsWith('.json'));
      assert.ok(receipt, 'The recovery receipt must already be published');
      assert.equal(JSON.parse(fs.readFileSync(path.join(directory, receipt), 'utf8')).reversalState, 'applying');
      for (const selection of [[], ['perf']]) {
        const [run] = historyReport(root, selection).runs;
        assert.equal(run.reversalState, 'applying');
        assert.deepEqual(run.applied, []);
        assert.deepEqual(
          run.planned?.map(({ id }) => id),
          [finding.id],
        );
        assert.equal(run.reversal, undefined);
      }
      assert.deepEqual(historyReport(root, ['maint']).runs, []);
      if (fs.readFileSync(existing, 'utf8') === 'original\n') {
        const runId = receipt.slice(0, -'.json'.length);
        assert.throws(() => runReverse({ directory: root, runId, apply: true, json: true }), /already in progress/);
      }
    }
    rename(source, destination);
  });
  const result = applyBulkFixes([finding], root, { recordReversal: true, verifyTypes: false });
  assert.equal(fs.readFileSync(existing, 'utf8'), 'updated\n');
  assert.ok(result.reversalId);
  const [run] = historyReport(root, ['perf']).runs;
  assert.equal(run.reversalState, 'applied');
  assert.deepEqual(
    run.applied?.map(({ id }) => id),
    [finding.id],
  );
  assert.equal(run.planned, undefined);
  assert.equal(
    JSON.parse(fs.readFileSync(path.join(directory, result.reversalId + '.json'), 'utf8')).reversalState,
    'applied',
  );
});

function twoFileReversalFixture(context: TestContext) {
  const fixture = twoFileProjectFixture(context);
  return { ...fixture, directory: enableHistory(fixture.root) };
}

function twoFileProjectFixture(context: TestContext) {
  const root = tempDirectory(context, 'loadwise-failed-apply-');
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  const files = ['first.txt', 'second.txt'].map((name) => path.join(root, name));
  for (const file of files) fs.writeFileSync(file, 'original\n');
  const finding: FixableFinding = {
    id: 'test',
    checker: 'perf',
    ruleId: 'test-rule',
    message: 'Update both files',
    fix: {
      changes: ['first.txt', 'second.txt'].map((file) => ({ file, line: 1, before: 'original', after: 'updated' })),
    },
  };
  return { root, files, finding };
}

test('a clean rollback of a failed reversal restores the applied receipt', (context) => {
  const { root, files, finding } = twoFileReversalFixture(context);
  const { reversalId } = applyBulkFixes([finding], root, { recordReversal: true });
  assert.ok(reversalId);
  const rename = fs.renameSync;
  context.mock.method(fs, 'renameSync', (from: string, to: string) => {
    if (to === files[1]) throw new Error('injected reverse failure');
    rename(from, to);
  });
  assert.throws(
    () => runReverse({ directory: root, runId: reversalId, apply: true, json: true }),
    /injected reverse failure/,
  );
  assert.equal(readReversalReceipt(root, reversalId).state, 'applied');
  for (const file of files) assert.equal(fs.readFileSync(file, 'utf8'), 'updated\n');
});

test('scoped maint history captures the formatted hunk written by the shared writer', (context) => {
  context.mock.method(console, 'log', () => {});
  const before = 'export const value = 1;';
  const after = 'export const value=2;';
  const prettier = path.dirname(fileURLToPath(import.meta.resolve('prettier/package.json')));
  const root = tempProject(context, {
    'package.json': '{"workspaces":["app"]}',
    'app/package.json': '{"name":"app"}',
    'app/site.ts': before + '\n',
    '.prettierrc': '{}',
    'node_modules/prettier/package.json': '{"name":"prettier","main":"index.cjs"}',
    'node_modules/prettier/index.cjs': `module.exports = require(${JSON.stringify(prettier)});`,
  });
  enableHistory(root);
  const change = { file: 'app/site.ts', line: 1, before, after };
  const finding = { id: 'test', ruleId: 'demo', message: 'demo', fix: { changes: [change] } };
  const options = { json: true, format: true, scope: { directory: root, workspace: ['app'] } };
  assert.equal(maintainability.applyChosenFixes([finding], ['test'], root, options), 0);
  const written = fs.readFileSync(path.join(root, change.file), 'utf8').trimEnd();
  assert.equal(written, 'export const value = 2;');
  const [run] = historyReport(root, ['maint']).runs;
  assert.deepEqual(run.applied?.[0].fix, { changes: [{ ...change, after: written }] });
});

test('scoped maint records intended hunks only when a failed batch cannot be restored', (context) => {
  context.mock.method(console, 'log', () => {});
  const root = tempProject(context, {
    'package.json': '{"workspaces":["app"]}',
    'app/package.json': '{"name":"app"}',
    'app/first.txt': 'original\n',
    'app/second.txt': 'original\n',
  });
  enableHistory(root);
  const ids = ['first', 'second'];
  const findings = ids.map((id) => ({
    id,
    ruleId: 'demo',
    message: 'demo',
    fix: { changes: [{ file: 'app/' + id + '.txt', line: 1, before: 'original', after: 'updated' }] },
  }));
  const options = { json: true, format: false, scope: { directory: root, workspace: ['app'] } };
  let concurrentEdit = false;
  const rename = fs.renameSync;
  const first = path.join(root, 'app', 'first.txt');
  context.mock.method(fs, 'renameSync', (from: string, to: string) => {
    if (to === path.join(root, 'app', 'second.txt')) {
      if (concurrentEdit) fs.writeFileSync(first, 'owner edit\n');
      throw new Error('injected write failure');
    }
    rename(from, to);
  });
  const apply = () => maintainability.applyChosenFixes(findings, ids, root, options);
  assert.equal(apply(), 2);
  assert.deepEqual(historyReport(root, ['maint']).runs, []);
  concurrentEdit = true;
  assert.equal(apply(), 2);
  assert.equal(fs.readFileSync(first, 'utf8'), 'owner edit\n');
  const [run] = historyReport(root, ['maint']).runs;
  assert.deepEqual(run.applied, []);
  assert.deepEqual(
    run.planned?.map(({ id }) => id),
    ids,
  );
  assert.deepEqual(run.planned?.[0].fix, findings[0].fix);
  assert.deepEqual(run.pendingReview, []);
  assert.deepEqual(run.manual, []);
  assert.match(String(run.failed?.[0].reason), /could not be restored/);
});

test('standalone checkers combine same-file hunks before committing a multi-file fix', async (context) => {
  context.mock.method(console, 'log', () => {});
  for (const checker of ['maint', 'perf']) {
    const { root, files, finding } = twoFileProjectFixture(context);
    fs.writeFileSync(files[0], 'original\nsecond\n');
    const changes = finding.fix.changes.map((change) => ({ ...change, file: path.resolve(root, change.file) }));
    changes.push({ file: files[0], line: 2, before: 'second', after: 'also updated' });
    const selected = { ...finding, checker, fix: { changes } };
    const options = { json: true, project: root, format: false };
    const status =
      checker === 'maint'
        ? maintainability.applyChosenFixes([selected], ['test'], root, options)
        : await performance.applyChosenFixes([selected], ['test'], options);
    assert.equal(status, 0);
    assert.equal(fs.readFileSync(files[0], 'utf8'), 'updated\nalso updated\n');
    assert.equal(fs.readFileSync(files[1], 'utf8'), 'updated\n');
  }
});

test('standalone multi-file edits roll back only the failed ID and report failed restoration', async (context) => {
  context.mock.method(console, 'log', () => {});
  for (const checker of ['maint', 'perf']) {
    for (const concurrentEdit of [false, true]) {
      const { root, files, finding } = twoFileProjectFixture(context);
      enableHistory(root);
      const independent = path.join(root, 'independent.txt');
      fs.writeFileSync(independent, 'previous');
      const first = {
        id: 'first',
        ruleId: 'first',
        message: 'First',
        checker,
        fix: { changes: [{ file: independent, line: 1, before: 'previous', after: 'accepted' }] },
      };
      const second = {
        ...finding,
        checker,
        fix: {
          changes: finding.fix.changes.map((change) => ({
            ...change,
            file: path.resolve(root, change.file),
          })),
        },
      };
      const rename = fs.renameSync;
      const fault = context.mock.method(fs, 'renameSync', (source: string, destination: string) => {
        if (destination === files[1]) {
          if (concurrentEdit) fs.writeFileSync(files[0], 'owner edit\n');
          throw new Error('injected write failure');
        }
        rename(source, destination);
      });
      const options = { json: true, project: root, format: false };
      const ids = ['first', 'test'];
      try {
        const status =
          checker === 'maint'
            ? maintainability.applyChosenFixes([first, second], ids, root, options)
            : await performance.applyChosenFixes([first, second], ids, options);
        assert.equal(status, 2);
      } finally {
        fault.mock.restore();
      }
      assert.equal(fs.readFileSync(independent, 'utf8'), 'accepted');
      assert.equal(fs.readFileSync(files[0], 'utf8'), concurrentEdit ? 'owner edit\n' : 'original\n');
      assert.equal(fs.readFileSync(files[1], 'utf8'), 'original\n');
      const [run] = historyReport(root, [checker]).runs;
      assert.deepEqual(
        run.applied?.map(({ id }) => id),
        ['first'],
      );
      const reason = String(run.failed?.[0]?.reason);
      assert.match(reason, /injected write failure/);
      assert.equal(reason.includes('could not be restored'), concurrentEdit);
      if (concurrentEdit) {
        assert.ok(reason.includes(files[0]));
        assert.equal(run.planned?.length, 1);
        assert.equal(run.planned?.[0].id, second.id);
        assert.deepEqual(run.planned?.[0].fix, second.fix);
      } else assert.equal(run.planned, undefined);
    }
  }
});

test('a one-off recorded apply does not turn history on for a project that never opted in', (context) => {
  const root = tempDirectory(context, 'loadwise-one-off-reversal-');
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  fs.writeFileSync(path.join(root, 'first.txt'), 'original\n');
  const finding: FixableFinding = {
    id: 'test',
    checker: 'perf',
    ruleId: 'test-rule',
    message: 'Update the file',
    fix: { changes: [{ file: 'first.txt', line: 1, before: 'original', after: 'updated' }] },
  };
  assert.equal(historyReport(root, []).enabled, false);
  applyBulkFixes([finding], root, { recordReversal: true, verifyTypes: false });
  assert.equal(fs.readFileSync(path.join(root, 'first.txt'), 'utf8'), 'updated\n');
  const disabled = historyReport(root, []);
  assert.equal(disabled.enabled, false);
  assert.equal(disabled.runs.length, 1);
  assert.deepEqual(disabled.reviews, []);
  assert.throws(
    () => saveReviewOutcomes(root, [{ checker: 'perf', id: 'test', status: 'verified', evidence: 'Checked.' }]),
    /Initialize local review history/,
  );
  enableHistory(root);
  const enabled = historyReport(root, []);
  assert.equal(enabled.enabled, true);
  assert.equal(enabled.runs.length, 1);
});

test('a failed receipt flush prevents a recorded apply from writing either file', (context) => {
  const { root, files, directory, finding } = twoFileReversalFixture(context);
  context.mock.method(fs, 'fsyncSync', () => {
    throw new Error('simulated receipt flush failure');
  });
  assert.throws(
    () => applyBulkFixes([finding], root, { recordReversal: true, verifyTypes: false }),
    /simulated receipt flush failure/,
  );
  for (const file of files) assert.equal(fs.readFileSync(file, 'utf8'), 'original\n');
  assert.deepEqual(
    fs.readdirSync(directory).filter((name) => name.endsWith('.json')),
    [],
  );
});

test('a recorded apply that rolls back cleanly leaves no receipt behind', (context) => {
  const { root, files, directory, finding } = twoFileReversalFixture(context);
  const rename = fs.renameSync;
  context.mock.method(fs, 'renameSync', (source: string, destination: string) => {
    if (destination === files[1]) throw new Error('simulated write failure');
    rename(source, destination);
  });
  assert.throws(
    () => applyBulkFixes([finding], root, { recordReversal: true, verifyTypes: false }),
    /simulated write failure/,
  );
  for (const file of files) assert.equal(fs.readFileSync(file, 'utf8'), 'original\n');
  assert.deepEqual(
    fs.readdirSync(directory).filter((name) => name.endsWith('.json')),
    [],
  );
  assert.deepEqual(historyReport(root, []).runs, []);
});

test('a recorded apply that cannot restore a file keeps its recovery receipt', (context) => {
  const { root, files, directory, finding } = twoFileReversalFixture(context);
  const rename = fs.renameSync;
  context.mock.method(fs, 'renameSync', (source: string, destination: string) => {
    if (destination === files[1]) {
      // Another writer changes the first file before the rollback reaches it.
      fs.writeFileSync(files[0], 'owner edit\n');
      throw new Error('simulated write failure');
    }
    rename(source, destination);
  });
  assert.throws(
    () => applyBulkFixes([finding], root, { recordReversal: true, verifyTypes: false }),
    /could not be restored/,
  );
  const receipts = fs.readdirSync(directory).filter((name) => name.endsWith('.json'));
  assert.equal(receipts.length, 1);
  assert.equal(JSON.parse(fs.readFileSync(path.join(directory, receipts[0]), 'utf8')).reversalState, 'applying');
});

test('history lists the receipt of a failed recorded apply in a project that never opted in', (context) => {
  const { root, files, finding } = twoFileProjectFixture(context);
  const rename = fs.renameSync;
  context.mock.method(fs, 'renameSync', (source: string, destination: string) => {
    if (destination === files[1]) {
      fs.writeFileSync(files[0], 'owner edit\n');
      throw new Error('simulated write failure');
    }
    rename(source, destination);
  });
  assert.throws(
    () => applyBulkFixes([finding], root, { recordReversal: true, verifyTypes: false }),
    /could not be restored/,
  );
  const report = historyReport(root, []);
  assert.equal(report.enabled, false);
  assert.equal(report.runs.length, 1);
  assert.equal(report.runs[0].reversalState, 'applying');
  const runId = report.runs[0].reversalId;
  assert.ok(runId);
  assert.equal(readReversalReceipt(root, runId).state, 'applying');
  // Check real history output both before and after opting into routine history.
  for (const enabled of [false, true]) {
    if (enabled) enableHistory(root);
    const history = historyReport(root, ['perf']);
    assert.equal(history.enabled, enabled);
    assert.deepEqual(history.runs[0].applied, []);
    fs.writeFileSync(path.join(root, 'history.json'), JSON.stringify(history));
    const verify = (outcomes: object[]) => {
      fs.writeFileSync(path.join(root, 'outcomes.json'), JSON.stringify({ outcomes }));
      return spawnSync(process.execPath, [bin, 'agent', 'verify', '--outcomes', 'outcomes.json', 'history.json'], {
        cwd: root,
        encoding: 'utf8',
      });
    };
    const empty = verify([]);
    assert.equal(empty.status, 1, empty.stderr);
    assert.equal(JSON.parse(empty.stdout).missing[0].id, finding.id);
    const reviewed = verify([
      {
        checker: 'perf',
        id: finding.id,
        status: 'deferred',
        evidence: 'Check the interrupted write against the owner edit.',
      },
    ]);
    assert.equal(reviewed.status, enabled ? 0 : 1, reviewed.stderr);
    assert.equal(JSON.parse(reviewed.stdout).reviewed, 1);
  }
});

test('a competing reversal must wait until the active run commits and releases its claim', (context) => {
  const root = tempDirectory(context, 'loadwise-reversal-claim-');
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  const first = path.join(root, 'first.txt');
  const second = path.join(root, 'second.txt');
  for (const file of [first, second]) fs.writeFileSync(file, 'updated');
  const directory = enableHistory(root);
  const result = {
    applied: [{ id: 'test', ruleId: 'test-rule', message: 'Captured edits' }],
    manual: [],
    pendingReview: [],
  };
  const reversalId = recordBulk(
    root,
    result,
    [first, second].map((file) => ({ file, before: 'original', after: 'updated' })),
  );
  assert.ok(reversalId);
  const exited = spawnSync(process.execPath, ['-e', '']);
  assert.equal(exited.status, 0);
  const stale = path.join(directory, `${reversalId}.reversal-${exited.pid}-${randomUUID()}.lock`);
  fs.writeFileSync(stale, '');
  const reverse = () => runReverse({ directory: root, runId: reversalId, apply: true, json: true });
  const rename = fs.renameSync;
  let competitorChecked = false;
  context.mock.method(fs, 'renameSync', (source: string, destination: string) => {
    rename(source, destination);
    if (destination === first && !competitorChecked) {
      competitorChecked = true;
      assert.throws(reverse, /already in progress/);
      assert.equal(fs.readFileSync(second, 'utf8'), 'updated');
    }
  });
  assert.equal(reverse(), 0);
  assert.equal(competitorChecked, true);
  assert.deepEqual(fs.readdirSync(directory), [reversalId + '.json']);
  for (const file of [first, second]) assert.equal(fs.readFileSync(file, 'utf8'), 'original');
  assert.throws(reverse, /already been reversed/);
});

for (const state of ['applying', 'reversing']) {
  test(`reversal recovers an interrupted ${state} receipt without overwriting other edits`, (context) => {
    const root = tempDirectory(context, 'loadwise-interrupted-reversal-');
    fs.writeFileSync(path.join(root, 'package.json'), '{}');
    const existing = path.join(root, 'existing.txt');
    const generated = path.join(root, 'generated.txt');
    fs.writeFileSync(existing, 'updated');
    const directory = enableHistory(root);
    const result = {
      applied: [{ id: 'test', ruleId: 'test-rule', message: 'Captured edits' }],
      manual: [],
      pendingReview: [],
    };
    const reversalId = recordBulk(root, result, [
      { file: generated, before: undefined, after: 'generated' },
      { file: existing, before: 'original', after: 'updated' },
    ]);
    assert.ok(reversalId);
    const receipt = path.join(directory, reversalId + '.json');
    const evidence = JSON.parse(fs.readFileSync(receipt, 'utf8'));
    fs.writeFileSync(receipt, JSON.stringify({ ...evidence, reversalState: state }));
    const reverse = () => runReverse({ directory: root, runId: reversalId, apply: true, json: true });
    fs.writeFileSync(generated, 'owner edit');
    assert.throws(reverse, /changed since/);
    assert.equal(fs.readFileSync(existing, 'utf8'), 'updated');
    fs.rmSync(generated);
    assert.equal(reverse(), 0);
    assert.equal(fs.readFileSync(existing, 'utf8'), 'original');
    assert.equal(fs.existsSync(generated), false);
    assert.throws(reverse, /already been reversed/i);
  });
}

function fixture(context: TestContext) {
  const root = tempDirectory(context, 'loadwise-history-');
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  fs.writeFileSync(path.join(root, 'tsconfig.json'), '{"files":["slow.ts","connection.ts"]}');
  // `fix` has no --include-contextual option, so the review-first rules in slow.ts are shown by config.
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  fs.writeFileSync(
    path.join(root, 'connection.ts'),
    'export const config = { ssl: { rejectUnauthorized: false as const } };',
  );
  const resetSource = () => fs.writeFileSync(path.join(root, 'slow.ts'), untouched + '\n' + example);
  resetSource();
  function run(...args: string[]) {
    const result = spawnSync(process.execPath, [bin, ...args], { cwd: root, encoding: 'utf8' });
    assert.equal(result.status, 0, result.stderr || result.stdout);
    return result.stdout;
  }
  const history = (...checkers: string[]) => JSON.parse(run('agent', 'history', ...checkers));
  return { root, run, history, resetSource };
}

test('automatic and explicit sessions share prior decisions while manual fixes require explicit recording', (context) => {
  const { root, run, history, resetSource } = fixture(context);
  context.after(() => {
    process.env.LOADWISE_AGENT = '0';
  });
  process.env.LOADWISE_AGENT = '1';
  assert.deepEqual(history(), { enabled: true, runs: [], reviews: [] });
  const decision = {
    checker: 'perf',
    id: 'reviewed-in-session',
    status: 'verified',
    evidence: 'Checked the first-match contract.',
  };
  assert.equal(saveReviewOutcomes(root, [decision]), 1);
  run('fix', '--yes', 'performance');
  const first = history();
  assert.equal(first.runs[0].applied.length, 3);

  process.env.LOADWISE_AGENT = '0';
  assert.deepEqual(history(), first);
  resetSource();
  run('fix', '--yes', 'performance');
  assert.deepEqual(history(), first);
  assert.equal(fs.existsSync(path.join(root, 'AGENTS.md')), false);
  assert.equal(fs.existsSync(path.join(root, 'CLAUDE.md')), false);

  run('agent', 'init');
  assert.equal(saveReviewOutcomes(root, [decision]), 0);
  const later = {
    ...decision,
    status: 'intentional',
    evidence: 'The exported interface preserves the documented first-match contract.',
  };
  assert.equal(saveReviewOutcomes(root, [later]), 1);
  resetSource();
  run('fix', '--yes', 'performance');
  const merged = history();
  assert.equal(merged.runs.length, 2);
  assert.deepEqual(merged.runs[0], first.runs[0]);
  assert.deepEqual(merged.reviews, [later]);
});

test('history in independent package-less projects does not use an ancestor workspace or home npm manifest', (context) => {
  const { root } = fixture(context);
  context.mock.method(os, 'homedir', () => root);
  const first = path.join(root, 'first');
  const second = path.join(root, 'second');
  const source = path.join(first, 'src');
  fs.mkdirSync(source, { recursive: true });
  fs.mkdirSync(second);
  fs.writeFileSync(path.join(first, 'jsconfig.json'), '{}');
  assert.equal(findProjectRoot(source), first);
  assert.equal(findProjectRoot(second), second);
  enableHistory(source);
  assert.equal(historyReport(first, []).enabled, true);
  assert.equal(historyReport(second, []).enabled, false);

  const nested = path.join(first, 'nested');
  fs.mkdirSync(nested);
  fs.writeFileSync(path.join(first, 'package.json'), '{}');
  fs.writeFileSync(path.join(nested, '.git'), 'gitdir: /example/worktrees/nested');
  assert.equal(findProjectRoot(nested), nested);
});

test('explicit sibling source fixes use the source project history; separate project batches are reported', (context) => {
  const caller = fixture(context);
  const target = fixture(context);
  const slow = path.relative(caller.root, path.join(target.root, 'slow.ts'));
  const cookie = path.relative(caller.root, path.join(target.root, 'connection.ts'));
  fs.appendFileSync(
    path.join(target.root, 'connection.ts'),
    "\ndeclare const res: any;\nres.cookie('session', 'x', { secure: true, sameSite: 'lax' });\n",
  );
  const spawnLoadwise = (...args: string[]) =>
    spawnSync(process.execPath, [bin, ...args], {
      cwd: caller.root,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '1' },
    });
  // The cookie flag fix needs individual review, so it is applied by id instead of by --yes.
  const run = (checker: string, ...files: string[]) => {
    if (checker !== 'sec') return spawnLoadwise(checker, ...files, '--fix', '--yes');
    const [file] = files;
    const scan = spawnLoadwise(checker, file, '--json');
    assert.ifError(scan.error);
    assert.ok(scan.stdout.trim(), scan.stderr || `Scan exited with ${scan.signal ?? scan.status} and no JSON`);
    const { id } = JSON.parse(scan.stdout).findings.find(
      ({ ruleId }: Finding) => ruleId === 'cookie-missing-security-flags',
    );
    return spawnLoadwise(checker, file, '--fix', '--only', id);
  };
  for (const [checker, file] of [
    ['perf', slow],
    ['sec', cookie],
  ]) {
    const result = run(checker, file);
    assert.equal(result.status, 0, result.stderr + result.stdout);
    assert.ok(target.history(checker).runs[0]?.applied.length, result.stderr + result.stdout);
  }
  assert.equal(caller.history().enabled, false);
  target.resetSource();
  const mixed = run('perf', slow, 'slow.ts');
  assert.equal(mixed.status, 0, mixed.stderr + mixed.stdout);
  assert.match(mixed.stderr, /separate projects/);
  assert.equal(target.history().runs.length, 2);
  assert.equal(caller.history().enabled, false);
});

test('only initialized projects append local history across fresh CLI processes, and clean scans retain earlier runs', (context) => {
  const { run, history, resetSource } = fixture(context);
  const empty = { enabled: false, runs: [], reviews: [] };
  run('fix', '--yes', 'performance');
  assert.deepEqual(history(), empty);
  resetSource();
  assert.match(run('agent', 'init'), /Local review history/);
  assert.deepEqual(history(), { ...empty, enabled: true });
  run('fix', '--yes', 'performance', 'security');
  const first = history();
  assert.equal(first.runs.length, 1);
  assert.equal(first.runs[0].applied.length, 3);
  assert.equal(first.runs[0].manual[0].checker, 'sec');
  assert.ok(!JSON.stringify(first).includes(untouched));
  assert.ok(
    first.runs[0].applied.every((item: FixableFinding) =>
      item.fix.changes.every((change: FixChange) => change.before && change.after),
    ),
  );
  assert.equal(history('security').runs[0].applied.length, 0);
  run('fix', '--yes', 'perf');
  assert.deepEqual(history(), first);
  const separate = fixture(context);
  assert.deepEqual(separate.history(), empty);
  resetSource();
  run('fix', '--all', 'performance');
  assert.equal(history().runs.length, 2);
  assert.deepEqual(history().runs[0], first.runs[0]);
});

test('targeted fixes record only successful actual hunks, including partial success, and outcomes are saved once', (context) => {
  const { run, history, root } = fixture(context);
  run('agent', 'init');
  const result = spawnSync(process.execPath, [bin, 'perf', 'slow.ts', '--json'], { cwd: root, encoding: 'utf8' });
  const [finding] = JSON.parse(result.stdout).findings;
  const selection = spawnSync(
    process.execPath,
    [bin, 'perf', 'slow.ts', '--fix', '--only', finding.id + ',bad', '--json'],
    { cwd: root, encoding: 'utf8' },
  );
  assert.equal(selection.status, 2, selection.stderr);
  const [runInfo] = history().runs;
  assert.deepEqual(
    runInfo.applied.map((item: Finding) => item.id),
    [finding.id],
  );
  assert.deepEqual(runInfo.failed, [{ id: 'bad', reason: 'unknown id', checker: 'perf' }]);
  assert.deepEqual(runInfo.alreadyApplied, []);
  for (const change of runInfo.applied[0].fix.changes) {
    assert.ok((untouched + '\n' + example).includes(change.before));
    assert.ok(fs.readFileSync(path.resolve(root, change.file), 'utf8').includes(change.after));
  }
  const verdict = { checker: 'perf', id: finding.id, status: 'verified', evidence: 'Diff and regression test match.' };
  assert.equal(saveReviewOutcomes(root, [verdict]), 1);
  assert.equal(saveReviewOutcomes(root, [verdict]), 0);
  assert.deepEqual(history('performance').reviews, [verdict]);
  assert.deepEqual(history('security').reviews, []);
  const revised = { ...verdict, evidence: 'Rechecked the modified caller.' };
  assert.equal(saveReviewOutcomes(root, [revised]), 1);
  assert.deepEqual(history().reviews, [revised]);
});

test('unsafe history storage leaves an applied fix successful without following a directory link', (context) => {
  const { root, run } = fixture(context);
  const directory = enableHistory(root);
  const destination = path.join(root, 'untrusted');
  fs.mkdirSync(destination);
  fs.rmdirSync(directory);
  fs.symlinkSync(destination, directory, process.platform === 'win32' ? 'junction' : 'dir');
  const fixed = spawnSync(process.execPath, [bin, 'fix', '--yes', 'performance', '--json'], {
    cwd: root,
    encoding: 'utf8',
  });
  assert.equal(fixed.status, 0, fixed.stderr);
  assert.equal(JSON.parse(fixed.stdout).applied.length, 3);
  assert.match(fixed.stderr, /review history unavailable/);
  assert.deepEqual(fs.readdirSync(destination), []);
  assert.match(run('agent', 'history', '--help'), /Usage/);
  assert.throws(() => saveReviewOutcomes(root, []), /private, user-owned/);
});

test(
  'per-checker terminal fixes retain accepted hunks and declined work across CLI sessions',
  { timeout: 20000 },
  async (context) => {
    const { root, history, run } = fixture(context);
    run('agent', 'init');
    const simulateTerminal = path.join(root, 'tty.cjs');
    fs.writeFileSync(simulateTerminal, "Object.defineProperty(process.stdin, 'isTTY', { value: true });");
    const child = spawn(process.execPath, ['--require', simulateTerminal, bin, 'perf', 'slow.ts', '--fix'], {
      cwd: root,
    });
    context.after(() => child.kill());
    const answers = ['y', 'n', 'q'];
    let output = '';
    child.stdout.setEncoding('utf8').on('data', (chunk) => {
      output += chunk;
      if (!output.includes('uit: ')) return;
      output = '';
      child.stdin.write(answers.shift() + '\n');
    });
    const exit = await new Promise((resolve, reject) => {
      child.on('error', reject);
      child.on('close', resolve);
    });
    assert.equal(exit, 0);
    assert.deepEqual(answers, []);
    const [interactive] = history('perf').runs;
    assert.equal(interactive.applied.length, 1);
    assert.equal(interactive.pendingReview.length, 2);
    assert.deepEqual(interactive.failed, []);
    run('perf', 'slow.ts', '--fix', '--yes');
    const records = history('performance').runs;
    assert.equal(records.length, 2);
    assert.deepEqual(
      records[1].applied.map(({ id }: Finding) => id).sort(),
      interactive.pendingReview.map(({ id }: Finding) => id).sort(),
    );
    run('perf', 'slow.ts', '--fix', '--yes');
    assert.deepEqual(history('perf').runs, records);
  },
);

test('history stores the actual shifted and merged lines and correctly identifies duplicate maintainability edits', async (context) => {
  const { root, history } = fixture(context);
  const directory = enableHistory(root);
  const file = path.join(root, 'edit.ts');
  const existing = "import { old, extra } from 'lib';";
  const merged = "import { old, extra, added } from 'lib';";
  fs.writeFileSync(file, ['// earlier user edit', existing, 'const value = 1;'].join('\n'));
  const finding: Finding = {
    id: 'merge',
    ruleId: 'merge',
    message: 'merge',
    fix: {
      changes: [{ file, line: 1, before: "import { old } from 'lib';", after: "import { old, added } from 'lib';" }],
    },
  };
  assert.equal(
    await performance.applyChosenFixes([finding], ['merge'], { json: true, project: root, checker: 'sec' }),
    0,
  );
  const [change] = history('security').runs[0].applied[0].fix.changes;
  assert.deepEqual(change, { file, line: 2, before: existing, after: merged });
  const shared = { changes: [{ file, line: 3, before: 'const value = 1;', after: '// extracted\nconst value = 1;' }] };
  const findings = ['first', 'second'].map((id): Finding => ({ id, ruleId: id, message: id, fix: shared }));
  assert.equal(maintainability.applyChosenFixes(findings, ['first', 'second'], root, { json: true }), 0);
  const [applied] = history('maintainability').runs;
  assert.deepEqual(applied.alreadyApplied, [{ id: 'second', checker: 'maint' }]);
  assert.deepEqual(applied.applied[0].fix.changes, shared.changes);
  if (process.platform !== 'win32') {
    assert.equal(fs.statSync(directory).mode & 0o777, 0o700);
    for (const name of fs.readdirSync(directory))
      assert.equal(fs.statSync(path.join(directory, name)).mode & 0o777, 0o600);
  }
});

test('checker-specific --yes scopes security and maintainability history to their own findings', (context) => {
  const { root, history, run } = fixture(context);
  const nest = path.join(root, 'node_modules/@nestjs/common');
  fs.mkdirSync(nest, { recursive: true });
  fs.writeFileSync(
    path.join(nest, 'index.d.ts'),
    'export declare class ValidationPipe { constructor(options?: object); }',
  );
  fs.appendFileSync(
    path.join(root, 'connection.ts'),
    [
      '',
      "import { ValidationPipe } from '@nestjs/common';",
      'export const pipe = new ValidationPipe();',
      'declare const res: any;',
      "res.cookie('session', 'x', { secure: true, sameSite: 'lax' });",
    ].join('\n'),
  );
  run('agent', 'init');
  // The cookie flag fix needs individual review, so choosing it by id is what applies it.
  const scan = spawnSync(process.execPath, [bin, 'sec', '--json'], { cwd: root, encoding: 'utf8' });
  const { id: cookieId } = JSON.parse(scan.stdout).findings.find(
    ({ ruleId }: Finding) => ruleId === 'cookie-missing-security-flags',
  );
  run('sec', '--fix', '--only', cookieId);
  const [security] = history('sec').runs;
  assert.deepEqual(
    security.applied.map(({ ruleId }: Finding) => ruleId),
    ['cookie-missing-security-flags'],
  );
  fs.writeFileSync(
    path.join(root, 'nested.cjs'),
    [
      'function pick(items, flag) {',
      '  let total = 0;',
      '  for (const item of items) {',
      '    if (item) {',
      '      if (flag || item.forced) {',
      '        if (item.value > 1) total += item.value;',
      '      }',
      '    }',
      '    total += 1;',
      '  }',
      '  return total;',
      '}',
      'module.exports = { pick };',
    ].join('\n'),
  );
  run('maint', '--fix', '--yes');
  const [maintainability] = history('maint').runs;
  assert.ok(maintainability.applied.some(({ ruleId }: Finding) => ruleId === 'deep-control-flow'));
  assert.equal(history().runs.length, 2);
});

test('history rejects a record swapped for a file whose id rounds to the same number', (context) => {
  const { root } = fixture(context);
  enableHistory(root);
  saveReviewOutcomes(root, [{ checker: 'perf', id: 'swapped', status: 'verified', evidence: 'Read the caller.' }]);
  const [otherId, listedId] = collidingFileIds;
  let openedId = listedId;
  const realLstat = fs.lstatSync;
  const realFstat = fs.fstatSync;
  context.mock.method(fs, 'lstatSync', (filename: fs.PathLike, options?: fs.StatSyncOptions) => {
    const stats = realLstat(filename, options);
    return stats && String(filename).endsWith('.review.json') ? withFileId(stats, listedId) : stats;
  });
  context.mock.method(fs, 'fstatSync', (fd: number, options?: fs.StatOptions) =>
    withFileId(realFstat(fd, options), openedId),
  );
  assert.equal(historyReport(root, []).reviews.length, 1);
  openedId = otherId;
  assert.throws(() => historyReport(root, []), /changed while opening/);
});
