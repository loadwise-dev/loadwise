import assert from 'node:assert/strict';
import { reviewFirstOptInConfig } from '../show-review-first.js';
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import type { FixChange, Finding } from '../../../lib/shared/types.js';
import type { TestContext } from 'node:test';
import type { FixableFinding } from '../../types/findings.js';
import { isolateHistory } from '../history-test-state.js';
import { safeCollections as example } from './safe-collections.js';
import { tempDirectory } from '../temp-project.js';
isolateHistory();

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
const untouched = '// existing unrelated change outside every edited hunk';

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
  function saveOutcomes(report: object, outcomes: object[]) {
    const names = { report: path.join(root, 'report.json'), outcomes: path.join(root, 'outcomes.json') };
    fs.writeFileSync(names.report, JSON.stringify(report));
    fs.writeFileSync(names.outcomes, JSON.stringify({ outcomes }));
    return JSON.parse(run('agent', 'verify', '--save', '--outcomes', 'outcomes.json', 'report.json')).saved;
  }
  return { root, run, history, resetSource, saveOutcomes };
}

/** Every project's history folder in the state home of this test file. */
function historyFolders(): string[] {
  const state = process.env[process.platform === 'win32' ? 'LOCALAPPDATA' : 'XDG_STATE_HOME'];
  assert.ok(state);
  const parent = path.join(state, 'loadwise', 'review-history');
  return fs.existsSync(parent) ? fs.readdirSync(parent).map((name) => path.join(parent, name)) : [];
}

test('automatic and explicit sessions share prior decisions while manual fixes require explicit recording', (context) => {
  const { root, run, history, resetSource, saveOutcomes } = fixture(context);
  context.after(() => {
    process.env.LOADWISE_AGENT = '0';
  });
  process.env.LOADWISE_AGENT = '1';
  assert.deepEqual(history(), { enabled: true, runs: [], reviews: [] });
  run('fix', '--yes', 'performance');
  const recorded = history();
  assert.equal(recorded.runs[0].applied.length, 3);
  const outcomes = recorded.runs[0].applied.map(({ id }: Finding) => ({
    checker: 'perf',
    id,
    status: 'verified',
    evidence: 'Checked the first-match contract.',
  }));
  assert.equal(saveOutcomes(recorded, outcomes), 3);
  const first = history();
  assert.equal(first.reviews.length, 3);

  process.env.LOADWISE_AGENT = '0';
  assert.deepEqual(history(), first);
  resetSource();
  run('fix', '--yes', 'performance');
  assert.deepEqual(history(), first);
  assert.equal(fs.existsSync(path.join(root, 'AGENTS.md')), false);
  assert.equal(fs.existsSync(path.join(root, 'CLAUDE.md')), false);

  run('agent', 'init');
  assert.deepEqual(history(), first);
  resetSource();
  run('fix', '--yes', 'performance');
  const merged = history();
  assert.equal(merged.runs.length, 2);
  assert.deepEqual(merged.runs[0], first.runs[0]);
  assert.deepEqual(merged.reviews, first.reviews);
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

test('targeted fixes record only successful actual hunks, including partial success, and outcomes stay with their checker', (context) => {
  const { run, history, root, saveOutcomes } = fixture(context);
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
  const [applied] = runInfo.applied;
  const verdict = { checker: 'perf', id: finding.id, status: 'verified', evidence: 'Diff and regression test match.' };
  assert.equal(saveOutcomes({ findings: [{ ...applied, checker: 'perf' }] }, [verdict]), 1);
  assert.deepEqual(
    history('performance').reviews.map(({ id, status }: Finding & { status: string }) => ({ id, status })),
    [{ id: finding.id, status: 'verified' }],
  );
  assert.deepEqual(history('security').reviews, []);
});

test('unsafe history storage leaves an applied fix successful without following a directory link', (context) => {
  const { root, run } = fixture(context);
  const earlier = new Set(historyFolders());
  run('agent', 'init');
  const [directory] = historyFolders().filter((folder) => !earlier.has(folder));
  assert.ok(directory);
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
