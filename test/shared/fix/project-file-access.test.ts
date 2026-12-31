import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash, randomUUID } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { projectFileAccess, writeFixUpdates } from '../../../lib/shared/fix/project-file-access.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import { closeEngineSession } from '../../../lib/shared/system/engine-session.js';
import { fileKey } from '../../../lib/shared/system/file-key.js';
import { CliUsageError } from '../../../lib/shared/system/sentry.js';
import { ReversalLockBusy } from '../../../lib/shared/fix/reversal-lock.js';
import * as maintainability from '../../../lib/shared/fix/checker-fix-maint.js';
import * as performance from '../../../lib/shared/fix/checker-fix-source.js';
import type { TestContext } from 'node:test';
import type { FixableFinding } from '../../types/findings.js';

function folder(context: TestContext, prefix: string): string {
  const base = process.env.LOCALAPPDATA ? path.join(process.env.LOCALAPPDATA, 'Temp', 'AI-Work') : os.tmpdir();
  fs.mkdirSync(base, { recursive: true });
  const directory = fs.mkdtempSync(path.join(base, prefix));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }));
  return directory;
}

// Writes one file through the batch writer, the only write path fixes have.
function writeOne(files: ReturnType<typeof projectFileAccess>, file: string, after: string, before?: string): void {
  files.writeFiles([{ file, before, after }]);
}

// Creating a symlink needs a privilege on Windows that a test run may not have.
function trySymlink(target: string, link: string, type: 'file' | 'dir'): boolean {
  try {
    fs.symlinkSync(target, link, type === 'dir' && process.platform === 'win32' ? 'junction' : type);
    return true;
  } catch {
    return false;
  }
}

test('paths outside the project root or holding NUL are refused', (context) => {
  const root = folder(context, 'loadwise-file-access-');
  const outside = folder(context, 'loadwise-file-access-outside-');
  fs.writeFileSync(path.join(outside, 'secret.ts'), 'export {};\n');
  const files = projectFileAccess([root]);
  assert.throws(() => files.readFile(path.join(outside, 'secret.ts')), /outside project root/);
  assert.throws(() => writeOne(files, '../escape.ts', 'x'), /outside project root/);
  assert.throws(() => writeOne(files, '.', 'x'), /outside project root/);
  assert.throws(() => files.readFile('a\0.ts'), /Invalid file path/);
  assert.equal(fs.existsSync(path.join(root, '..', 'escape.ts')), false);
});

test('a link that leads out of the project is refused for reads, writes and new files', (context) => {
  const root = folder(context, 'loadwise-file-access-');
  const outside = folder(context, 'loadwise-file-access-outside-');
  fs.writeFileSync(path.join(outside, 'target.ts'), 'const a = 1;\n');
  const fileLink = trySymlink(path.join(outside, 'target.ts'), path.join(root, 'linked.ts'), 'file');
  const folderLink = trySymlink(outside, path.join(root, 'linked-folder'), 'dir');
  if (!fileLink && !folderLink) {
    context.skip('symlinks need a privilege this run does not have');
    return;
  }
  const files = projectFileAccess([root]);
  if (fileLink) {
    assert.throws(() => files.readFile('linked.ts'), /outside project root/);
    assert.throws(() => writeOne(files, 'linked.ts', 'const a = 2;\n', 'const a = 1;\n'), /outside project root/);
  }
  if (folderLink) assert.throws(() => writeOne(files, 'linked-folder/new/file.ts', 'x'), /outside project root/);
  assert.equal(fs.readFileSync(path.join(outside, 'target.ts'), 'utf8'), 'const a = 1;\n');
  assert.deepEqual(fs.readdirSync(outside), ['target.ts']);
});

test('a link inside the project is written where it points', (context) => {
  const root = folder(context, 'loadwise-file-access-');
  fs.writeFileSync(path.join(root, 'real.ts'), 'const a = 1;\n');
  if (!trySymlink(path.join(root, 'real.ts'), path.join(root, 'alias.ts'), 'file')) {
    context.skip('symlinks need a privilege this run does not have');
    return;
  }
  writeOne(projectFileAccess([root]), 'alias.ts', 'const a = 2;\n', 'const a = 1;\n');
  assert.equal(fs.lstatSync(path.join(root, 'alias.ts')).isSymbolicLink(), true);
  assert.equal(fs.readFileSync(path.join(root, 'real.ts'), 'utf8'), 'const a = 2;\n');
});

for (const [writer, moment] of [
  ['writeFiles', 'before'],
  ['writeFiles', 'after'],
  ['writeFixUpdates', 'before'],
  ['writeFixUpdates', 'after'],
] as const) {
  test(`${writer} refuses a folder swapped for a link out of the project ${moment} the staged file is written`, (context) => {
    const root = folder(context, 'loadwise-file-access-');
    const outside = folder(context, 'loadwise-file-access-outside-');
    const source = path.join(root, 'src');
    fs.mkdirSync(source);
    fs.writeFileSync(path.join(source, 'a.ts'), 'const a = 1;\n');
    fs.writeFileSync(path.join(outside, 'a.ts'), 'outside\n');
    const probe = path.join(root, 'probe');
    if (!trySymlink(outside, probe, 'dir')) {
      context.skip('symlinks need a privilege this run does not have');
      return;
    }
    fs.unlinkSync(probe);
    const files = projectFileAccess([root]);
    files.readFile('src/a.ts');
    const target = path.join(fs.realpathSync.native(source), 'a.ts');
    const write =
      writer === 'writeFiles'
        ? () => writeOne(files, 'src/a.ts', 'const a = 2;\n', 'const a = 1;\n')
        : () => writeFixUpdates([{ file: target, before: 'const a = 1;\n', after: 'const a = 2;\n' }]);
    const { closeSync, openSync } = fs;
    let swapped = false;
    let stagedDescriptor: number | undefined;
    const swap = () => {
      swapped = true;
      fs.renameSync(source, source + '-moved');
      assert.equal(trySymlink(outside, source, 'dir'), true);
    };
    // Swap the folder after every path check passed: before the staged file is created, or once it holds the text
    // (Windows refuses to rename a folder while a file in it is open).
    context.mock.method(fs, 'openSync', (...args: Parameters<typeof fs.openSync>) => {
      const staged = !swapped && String(args[0]).endsWith('.tmp');
      if (staged && moment === 'before') swap();
      const descriptor = openSync(...args);
      if (staged) stagedDescriptor = descriptor;
      return descriptor;
    });
    context.mock.method(fs, 'closeSync', (descriptor: number) => {
      closeSync(descriptor);
      if (!swapped && descriptor === stagedDescriptor && moment === 'after') swap();
    });
    const writes = context.mock.method(fs, 'writeFileSync');
    assert.throws(write, /File changed while applying fixes/);
    assert.equal(swapped, true);
    assert.equal(fs.readFileSync(path.join(outside, 'a.ts'), 'utf8'), 'outside\n');
    // Text never reaches the outside folder: a staged file created there is checked while still empty and removed.
    assert.equal(writes.mock.callCount(), moment === 'before' ? 0 : 1);
    assert.deepEqual(fs.readdirSync(outside), ['a.ts']);
    assert.equal(fs.readFileSync(path.join(source + '-moved', 'a.ts'), 'utf8'), 'const a = 1;\n');
  });
}

test('a byte order mark stays out of the read text and is written back', (context) => {
  const root = folder(context, 'loadwise-file-access-');
  fs.writeFileSync(path.join(root, 'marked.ts'), '\uFEFFconst a = 1;\n');
  const files = projectFileAccess([root]);
  assert.equal(files.readFile('marked.ts'), 'const a = 1;\n');
  writeOne(files, 'marked.ts', 'const a = 2;\n', 'const a = 1;\n');
  assert.equal(fs.readFileSync(path.join(root, 'marked.ts'), 'utf8'), '\uFEFFconst a = 2;\n');
  writeOne(files, 'plain.ts', 'const b = 1;\n');
  assert.equal(fs.readFileSync(path.join(root, 'plain.ts'), 'utf8'), 'const b = 1;\n');
});

test('performance applies a generated first-line fix and keeps the byte order mark', (context) => {
  const root = folder(context, 'loadwise-file-access-');
  const file = path.join(root, 'clone.ts');
  const sample = (copy: string) => `export function run(items: object[]) {\n  return items.map(() => ${copy});\n}\n`;
  const before = sample("JSON.parse(JSON.stringify({ active: true, tags: ['ready'] }))");
  const fixed = "return items.map(() => structuredClone({ active: true, tags: ['ready'] }));\n}\n";
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  const cli = (...args: string[]) =>
    spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), 'perf', ...args], {
      cwd: root,
      encoding: 'utf8',
    });
  const applyTheFix = (...args: string[]) => {
    fs.writeFileSync(file, '\uFEFF' + before);
    const scan = cli('--json', '--all-findings');
    const reported: { id: string; ruleId: string }[] = JSON.parse(scan.stdout).findings;
    const clone = reported.find((entry) => entry.ruleId === 'json-roundtrip-clone');
    assert.ok(clone, scan.stdout + scan.stderr);
    const applied = cli('--fix', '--only', clone.id, '--no-format', ...args);
    assert.equal(applied.status, 0, applied.stdout + applied.stderr);
    return fs.readFileSync(file, 'utf8');
  };

  const commented = applyTheFix();
  assert.ok(commented.startsWith('\uFEFF'), commented);
  assert.match(commented, /\/\/ Loadwise json-roundtrip-clone/);
  assert.ok(commented.endsWith(fixed), commented);
  assert.equal(commented.lastIndexOf('\uFEFF'), 0);
  assert.equal(applyTheFix('--no-comments'), '\uFEFF' + sample("structuredClone({ active: true, tags: ['ready'] })"));
});

test('writes refuse hard-linked project files and leave both names intact', (context) => {
  const root = folder(context, 'loadwise-file-access-');
  const original = path.join(root, 'original.ts');
  const alias = path.join(root, 'alias.ts');
  fs.writeFileSync(original, 'original text');
  fs.linkSync(original, alias);
  const files = projectFileAccess([root]);
  assert.throws(() => files.readFile('original.ts'), /hard.link/i);
  assert.throws(() => writeOne(files, 'original.ts', 'new text', 'original text'), /hard.link/i);
  assert.equal(fs.readFileSync(original, 'utf8'), 'original text');
  assert.equal(fs.readFileSync(alias, 'utf8'), 'original text');
  assert.equal(fs.statSync(original).nlink, 2);
});

test('writes preserve a dangling project symlink', (context) => {
  const root = folder(context, 'loadwise-file-access-');
  const missing = path.join(root, 'missing.ts');
  const alias = path.join(root, 'alias.ts');
  if (!trySymlink(missing, alias, 'file')) {
    context.skip('symlinks need a privilege this run does not have');
    return;
  }
  assert.throws(() => writeOne(projectFileAccess([root]), 'alias.ts', 'new text'), /dangling.*symbolic link/i);
  assert.equal(fs.lstatSync(alias).isSymbolicLink(), true);
  assert.equal(fs.existsSync(missing), false);
});

test('failed precommit checks remove only newly created empty parent directories', (context) => {
  const root = fs.realpathSync.native(folder(context, 'loadwise-file-access-'));
  const file = path.join(root, 'new', 'nested', 'file.txt');
  const abort = () => {
    throw new Error('snapshot changed');
  };
  assert.throws(
    () => writeFixUpdates([{ file, before: undefined, after: 'after' }], undefined, abort),
    /snapshot changed/,
  );
  assert.deepEqual(fs.readdirSync(root), []);
});

test('a new file is created with its folders, and a replaced file keeps its mode', (context) => {
  const root = folder(context, 'loadwise-file-access-');
  const files = projectFileAccess([root]);
  writeOne(files, path.join('migrations', '0002_index', 'migration.sql'), 'CREATE INDEX a ON b (c);\n');
  assert.equal(
    fs.readFileSync(path.join(root, 'migrations', '0002_index', 'migration.sql'), 'utf8'),
    'CREATE INDEX a ON b (c);\n',
  );
  const script = path.join(root, 'run.ts');
  fs.writeFileSync(script, 'const a = 1;\n');
  fs.chmodSync(script, 0o755);
  const mode = fs.statSync(script).mode & 0o777;
  writeOne(files, 'run.ts', 'const a = 2;\n', 'const a = 1;\n');
  assert.equal(fs.readFileSync(script, 'utf8'), 'const a = 2;\n');
  assert.equal(fs.statSync(script).mode & 0o777, mode);
  assert.deepEqual(fs.readdirSync(root).sort(), ['migrations', 'run.ts']);
});

test(
  'rolling back a replaced file keeps its permission bits under a narrower umask',
  { skip: process.platform === 'win32' && 'Windows has no POSIX permission bits' },
  (context) => {
    const root = fs.realpathSync.native(folder(context, 'loadwise-file-access-'));
    // Near the 255-byte name limit, so a rollback temporary named after the target would be too long.
    const scriptName = 'a'.repeat(240) + '.ts';
    const script = path.join(root, scriptName);
    const created = path.join(root, 'created.ts');
    fs.writeFileSync(script, 'before\n');
    fs.chmodSync(script, 0o775);
    const previousUmask = process.umask(0o077);
    context.after(() => process.umask(previousUmask));
    // Creating the same file twice fails the commit after the replacement, which forces a rollback.
    const creation = { file: created, before: undefined, after: 'new\n' };
    assert.throws(
      () => writeFixUpdates([{ file: script, before: 'before\n', after: 'after\n' }, creation, creation]),
      /File changed while applying fixes/,
    );
    assert.equal(fs.readFileSync(script, 'utf8'), 'before\n');
    assert.equal(fs.statSync(script).mode & 0o777, 0o775);
    assert.deepEqual(fs.readdirSync(root), [scriptName]);
  },
);

test('a read-only fix target is a usage error and leaves the batch unchanged', (context) => {
  const root = fs.realpathSync.native(folder(context, 'loadwise-file-access-'));
  const files = ['first.ts', 'second.ts'].map((name) => path.join(root, name));
  const updates = files.map((file) => ({ file, before: 'original', after: 'fixed' }));
  for (const file of files) fs.writeFileSync(file, 'original');
  const access = fs.accessSync;
  // Simulate Windows and POSIX denials even on CI runners that can write through read-only mode bits.
  let code = 'EPERM';
  context.mock.method(fs, 'accessSync', (file: fs.PathLike, mode?: number) => {
    if (file === files[1] && mode === fs.constants.W_OK) throw Object.assign(new Error(code), { code });
    access(file, mode);
  });
  for (code of ['EPERM', 'EACCES', 'EROFS']) {
    assert.throws(
      () => writeFixUpdates(updates),
      (error) =>
        error instanceof CliUsageError &&
        error.message === `Cannot write ${files[1]}: it is read-only. No files changed.`,
    );
    for (const file of files) assert.equal(fs.readFileSync(file, 'utf8'), 'original');
    assert.deepEqual(fs.readdirSync(root).sort(), ['first.ts', 'second.ts']);
  }
  code = 'EIO';
  assert.throws(
    () => writeFixUpdates(updates),
    (error) => error instanceof Error && error.message === 'EIO',
  );
});

test('a competing fix cannot replace the target between the final check and rename', (context) => {
  const root = fs.realpathSync.native(folder(context, 'loadwise-file-access-'));
  const file = path.join(root, 'target.txt');
  fs.writeFileSync(file, 'original');
  const rename = fs.renameSync;
  let competing = false;
  context.mock.method(fs, 'renameSync', (from: string, to: string) => {
    if (to === file && !competing) {
      competing = true;
      assert.throws(() => writeFixUpdates([{ file, before: 'original', after: 'competing' }]), /already in progress/);
    }
    rename(from, to);
  });
  writeFixUpdates([{ file, before: 'original', after: 'first' }]);
  assert.equal(competing, true);
  assert.equal(fs.readFileSync(file, 'utf8'), 'first');
  assert.deepEqual(fs.readdirSync(root), ['target.txt']);
});

test('fixes leave a hard-linked owner claim untouched even when its PID is stale', (context) => {
  const root = fs.realpathSync.native(folder(context, 'loadwise-file-access-'));
  const file = path.join(root, 'target.txt');
  fs.writeFileSync(file, 'original');
  const key = createHash('sha256').update(fileKey(file)).digest('hex');
  const claim = path.join(root, `.loadwise-${key}.reversal-active.lock`);
  const original = path.join(root, 'owner');
  fs.writeFileSync(original, `99999999-${randomUUID()}.lock`);
  try {
    fs.linkSync(original, claim);
  } catch {
    return context.skip('hard links unavailable');
  }
  assert.throws(() => writeFixUpdates([{ file, before: 'original', after: 'changed' }]), ReversalLockBusy);
  assert.equal(fs.statSync(claim).nlink, 2);
  assert.equal(fs.readFileSync(file, 'utf8'), 'original');
});

test('a live target claim blocks competing writes regardless of age and is named in the refusal', (context) => {
  const root = fs.realpathSync.native(folder(context, 'loadwise-file-access-'));
  const file = path.join(root, 'target.txt');
  fs.writeFileSync(file, 'original');
  const key = createHash('sha256').update(fileKey(file)).digest('hex');
  const claim = path.join(root, `.loadwise-${key}.reversal-${process.pid}-${randomUUID()}.lock`);
  fs.writeFileSync(claim, '');
  assert.throws(
    () => writeFixUpdates([{ file, before: 'original', after: 'first' }]),
    (error: Error) =>
      error instanceof ReversalLockBusy &&
      error.message.includes('already in progress') &&
      error.message.includes(claim),
  );
  assert.equal(fs.readFileSync(file, 'utf8'), 'original');
  const anHourAgo = new Date(Date.now() - 60 * 60 * 1000);
  fs.utimesSync(claim, anHourAgo, anHourAgo);
  assert.throws(() => writeFixUpdates([{ file, before: 'original', after: 'first' }]), /already in progress/);
  assert.equal(fs.readFileSync(file, 'utf8'), 'original');
  fs.unlinkSync(claim);
  writeFixUpdates([{ file, before: 'original', after: 'first' }]);
  assert.equal(fs.readFileSync(file, 'utf8'), 'first');
  assert.deepEqual(fs.readdirSync(root), ['target.txt']);
});

test('a concurrent edit during rollback keeps both the owner edit and the original backup', (context) => {
  const root = fs.realpathSync.native(folder(context, 'loadwise-file-access-'));
  const file = path.join(root, 'target.txt');
  fs.writeFileSync(file, 'original');
  const failCommit = () => {
    fs.writeFileSync(file, 'owner edit');
    throw new Error('commit failed');
  };
  assert.throws(
    () => writeFixUpdates([{ file, before: 'original', after: 'replacement' }], failCommit),
    /original saved at/,
  );
  assert.equal(fs.readFileSync(file, 'utf8'), 'owner edit');
  const backups = fs.readdirSync(root).filter((name) => name.endsWith('.tmp'));
  assert.equal(backups.length, 1);
  assert.equal(fs.readFileSync(path.join(root, backups[0]), 'utf8'), 'original');
});

test('failed rollback preserves complete original copies and reports their locations', (context) => {
  const root = fs.realpathSync.native(folder(context, 'loadwise-file-access-'));
  const replaced = path.join(root, 'replaced.txt');
  const removed = path.join(root, 'removed.txt');
  fs.writeFileSync(replaced, 'first original');
  fs.writeFileSync(removed, 'second original');
  fs.chmodSync(replaced, 0o755);
  fs.chmodSync(removed, 0o644);
  const updates = [
    { file: replaced, before: 'first original', after: 'replacement' },
    { file: removed, before: 'second original', after: undefined },
  ];
  const failCommit = () => {
    for (const name of fs.readdirSync(root).filter((entry) => entry.endsWith('.tmp'))) {
      if (process.platform !== 'win32') assert.equal(fs.statSync(path.join(root, name)).mode & 0o777, 0o600);
    }
    fs.writeFileSync(removed, 'owner edit');
    context.mock.method(fs, 'renameSync', () => {
      throw new Error('rollback failed');
    });
    throw new Error('commit failed');
  };
  assert.throws(
    () => writeFixUpdates(updates, failCommit),
    (error: Error) => {
      const backups = fs
        .readdirSync(root)
        .filter((name) => name.endsWith('.tmp'))
        .map((name) => path.join(root, name));
      assert.deepEqual(backups.map((file) => fs.readFileSync(file, 'utf8')).sort(), [
        'first original',
        'second original',
      ]);
      for (const backup of backups) {
        assert.ok(error.message.includes(backup));
        if (process.platform !== 'win32') assert.equal(fs.statSync(backup).mode & 0o777, 0o600);
      }
      return true;
    },
  );
  assert.equal(fs.readFileSync(replaced, 'utf8'), 'replacement');
  assert.equal(fs.readFileSync(removed, 'utf8'), 'owner edit');
});

test('maintainability refuses hard-linked targets and continues to the next chosen fix', (context) => {
  const root = folder(context, 'loadwise-file-access-');
  const original = path.join(root, 'original.txt');
  const plain = path.join(root, 'plain.txt');
  fs.writeFileSync(original, 'before\n');
  fs.linkSync(original, path.join(root, 'alias.txt'));
  fs.writeFileSync(plain, 'before\n');
  const finding = (id: string, file: string): FixableFinding => ({
    id,
    ruleId: 'test-rule',
    message: 'test message',
    checker: 'test',
    file,
    line: 1,
    fix: { changes: [{ file, line: 1, before: 'before', after: 'after' }] },
  });
  const extraction = finding('extraction', 'original.txt');
  extraction.fix.changes.push({ file: 'new.txt', line: 1, before: '', after: 'new\n', create: true });
  const output = context.mock.method(console, 'log', () => {});
  const findings = [finding('linked', 'original.txt'), extraction, finding('plain', 'plain.txt')];
  assert.equal(
    maintainability.applyChosenFixes(findings, ['linked', 'extraction', 'plain'], root, {
      json: true,
      format: false,
    }),
    2,
  );
  const report = JSON.parse(output.mock.calls[0].arguments[0]);
  assert.deepEqual(report.applied, ['plain']);
  assert.deepEqual(
    report.failed.map(({ id }: { id: string }) => id),
    ['linked', 'extraction'],
  );
  assert.equal(fs.readFileSync(original, 'utf8'), 'before\n');
  assert.equal(fs.readFileSync(plain, 'utf8'), 'after\n');
  assert.equal(fs.existsSync(path.join(root, 'new.txt')), false);
});

test('paths resolve against the given base and stay limited to the root', (context) => {
  const root = folder(context, 'loadwise-file-access-');
  fs.mkdirSync(path.join(root, 'src'));
  fs.writeFileSync(path.join(root, 'src', 'a.ts'), 'const a = 1;\n');
  const files = projectFileAccess([root], path.join(root, 'src'));
  assert.equal(files.readFile('a.ts'), 'const a = 1;\n');
  writeOne(files, '../b.ts', 'const b = 1;\n');
  assert.equal(fs.readFileSync(path.join(root, 'b.ts'), 'utf8'), 'const b = 1;\n');
  assert.throws(() => writeOne(files, '../../c.ts', 'x'), /outside project root/);
});

test('a canonical working directory can write inside an aliased project root', (context) => {
  const parent = folder(context, 'loadwise-file-access-');
  const root = path.join(parent, 'project');
  const alias = path.join(parent, 'alias');
  fs.mkdirSync(root);
  if (!trySymlink(root, alias, 'dir')) {
    context.skip('directory links are unavailable');
    return;
  }
  const files = projectFileAccess([alias], fs.realpathSync.native(root));
  writeOne(files, 'created.txt', 'fixture\n');
  assert.equal(fs.readFileSync(path.join(root, 'created.txt'), 'utf8'), 'fixture\n');
});

test('a run that names files in two projects may write in both and nowhere else', (context) => {
  const first = folder(context, 'loadwise-file-access-');
  const second = folder(context, 'loadwise-file-access-');
  const third = folder(context, 'loadwise-file-access-');
  const files = projectFileAccess([first, second], first);
  writeOne(files, 'a.ts', 'const a = 1;\n');
  writeOne(files, path.join(second, 'b.ts'), 'const b = 1;\n');
  assert.throws(() => writeOne(files, path.join(third, 'c.ts'), 'x'), /outside project root/);
  assert.equal(fs.readFileSync(path.join(second, 'b.ts'), 'utf8'), 'const b = 1;\n');
});

test('performance --fix --only fails a fix outside the project and still applies the others', async (context) => {
  const root = folder(context, 'loadwise-file-access-');
  const outside = folder(context, 'loadwise-file-access-outside-');
  const before = 'const total = compute(1, 2);';
  const after = 'const total = compute(2, 1);';
  fs.writeFileSync(path.join(root, 'inside.ts'), before + '\n');
  fs.writeFileSync(path.join(outside, 'outside.ts'), before + '\n');
  const finding = (id: string, file: string): FixableFinding => ({
    id,
    ruleId: 'test-rule',
    message: 'test message',
    checker: 'test',
    file,
    line: 1,
    fix: { changes: [{ file, line: 1, before, after }] },
  });
  const previous = process.cwd();
  process.chdir(root);
  const output: string[] = [];
  context.mock.method(console, 'log', (line: string) => output.push(line));
  try {
    const findings = [
      finding('out', path.relative(root, path.join(outside, 'outside.ts'))),
      finding('in', 'inside.ts'),
    ];
    assert.equal(
      await performance.applyChosenFixes(findings, ['out', 'in'], { json: true, format: false, roots: [root] }),
      2,
    );
  } finally {
    process.chdir(previous);
    // The engine session started in the project folder, which Windows cannot remove while a process works in it.
    await closeEngineSession();
  }
  const report = JSON.parse(output.join('\n'));
  assert.deepEqual(report.applied, ['in']);
  assert.match(report.failed[0].reason, /outside project root/);
  assert.equal(fs.readFileSync(path.join(outside, 'outside.ts'), 'utf8'), before + '\n');
  assert.equal(fs.readFileSync(path.join(root, 'inside.ts'), 'utf8'), after + '\n');
});

test('strict fix reads distinguish a missing target and invalid bytes that appeared after planning', (context) => {
  const root = fs.realpathSync.native(folder(context, 'loadwise-file-access-'));
  const good = path.join(root, 'existing.ts');
  const invalid = path.join(root, 'legacy.ts');
  const created = path.join(root, 'new.ts');
  const bytes = Buffer.from([0x80]);
  fs.writeFileSync(good, 'safe');
  fs.writeFileSync(invalid, 'before');
  const access = projectFileAccess([root]);
  assert.equal(access.readFile('legacy.ts'), 'before');
  fs.writeFileSync(invalid, bytes);
  assert.throws(() => writeOne(access, 'legacy.ts', 'after', 'before'), /Invalid UTF-8.*legacy\.ts/);
  assert.throws(
    () =>
      writeFixUpdates([
        { file: good, before: 'safe', after: 'updated' },
        { file: created, before: undefined, after: 'created' },
        { file: invalid, before: '\uFFFD', after: 'after' },
      ]),
    /Invalid UTF-8.*legacy\.ts/,
  );
  assert.deepEqual(fs.readFileSync(invalid), bytes);
  assert.equal(fs.readFileSync(good, 'utf8'), 'safe');
  assert.equal(fs.existsSync(created), false);
});
