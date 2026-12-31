import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { describe, test } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import type { Finding } from '../../lib/shared/types.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

function temporaryRepository(context: TestContext) {
  const directory = fs.realpathSync(tempDirectory(context, 'loadwise-improve-sql-'));
  git(directory, 'init', '-q', '-b', 'main');
  return directory;
}

function git(cwd: string, ...args: string[]) {
  return execFileSync('git', ['-c', 'user.name=Test', '-c', 'user.email=test@example.invalid', ...args], {
    cwd,
    encoding: 'utf8',
    stdio: ['pipe', 'pipe', 'pipe'],
  });
}

function write(root: string, name: string, text: string) {
  fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
  fs.writeFileSync(path.join(root, name), text);
}

describe('--changed-since migrations', () => {
  function enforcedFiles(root: string) {
    const run = spawnSync(
      process.execPath,
      [bin, 'rel', 'migrations', '--changed-since', 'main', '--dialect', 'postgres', '--json'],
      {
        cwd: root,
        encoding: 'utf8',
      },
    );
    const report: { findings: Finding[] } = JSON.parse(run.stdout);
    const enforced = report.findings.filter((finding) => !finding.contextualReason);
    return [...new Set(enforced.map((finding) => finding.file))];
  }

  const drops = Array.from({ length: 20 }, (_, index) => `ALTER TABLE t DROP COLUMN c${index};`).join('\n') + '\n';

  function renamedMigration(context: TestContext, edit: string) {
    const root = temporaryRepository(context);
    write(root, 'migrations/001_old.sql', drops);
    write(root, 'migrations/002_kept.sql', 'ALTER TABLE t DROP COLUMN kept;\n');
    git(root, 'add', '.');
    git(root, 'commit', '-q', '-m', 'base');
    git(root, 'checkout', '-q', '-b', 'feature');
    git(root, 'mv', 'migrations/001_old.sql', 'migrations/001_new.sql');
    write(root, 'migrations/001_new.sql', drops + edit);
    git(root, 'commit', '-q', '-am', 'rename');
    return root;
  }

  test('a renamed and edited migration is enforced under its new path', (context) => {
    assert.deepEqual(enforcedFiles(renamedMigration(context, 'ALTER TABLE t DROP COLUMN added;\n')), [
      'migrations/001_new.sql',
    ]);
  });

  test('a migration renamed without edits stays unenforced', (context) => {
    assert.deepEqual(enforcedFiles(renamedMigration(context, '')), []);
  });
});

describe('changed lines with quoted git paths', () => {
  test('maintainability --staged finds a staged file whose name git quotes', (context) => {
    const root = temporaryRepository(context);
    write(root, 'package.json', '{}');
    git(root, 'add', '.');
    git(root, 'commit', '-q', '-m', 'base');
    // Git quotes a non-ASCII name in its diff headers.
    write(
      root,
      'src/café.js',
      'export function read(a, b, c, d, e, f, g, h) {\n  return [a, b, c, d, e, f, g, h];\n}\n',
    );
    git(root, 'add', '.');

    const run = spawnSync(process.execPath, [bin, 'maint', '--staged', '--all-findings', '--json', '.'], {
      cwd: root,
      encoding: 'utf8',
    });
    const report: { findings: Finding[] } = JSON.parse(run.stdout);
    assert.ok(
      report.findings.some((finding) => finding.file?.endsWith('café.js')),
      run.stdout + run.stderr,
    );
  });
});
