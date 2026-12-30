import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { pathToFileURL } from 'node:url';
import { tempDirectory } from '../shared/temp-project.js';
import { errorCode } from '../../lib/shared/system/error-code.js';
import { codeActions, codeLenses, fixAllKind } from '../../lib/editor/actions.js';
import { buildDiagnostics, hoverFor } from '../../lib/editor/diagnostics.js';
import { createDismissals, dismissalsPath } from '../../lib/editor/dismissals.js';
import { createEditorDocument, readDiskDocument } from '../../lib/editor/editor-document.js';
import { fixAllEdit, fixEdit, missingFolders, targetError } from '../../lib/editor/fix-edits.js';
import { inlineFix } from '../../lib/editor/inline-fix.js';
import { classifyChange, watchedGlobs, watchPatternsFor } from '../../lib/editor/workspace-files.js';
import { filenameOf, readEditorSnapshotText, samePathSpelling } from '../../lib/editor/workspace-paths.js';
import type { FixWorkspace } from '../../lib/editor/fix-edits.js';
import type { WorkspaceFix } from '../../lib/editor/diagnostics.js';

// A junction needs no administrator rights on Windows; elsewhere it is an ordinary directory link.
function linkFolder(target: string, link: string): void {
  fs.symlinkSync(target, link, 'junction');
}

function diskWorkspace(root: string): FixWorkspace {
  return {
    rootFor: () => root,
    documentFor: (file, diskFile = file) => readDiskDocument(diskFile),
    uriFor: (filename) => 'file:///' + filename,
    keyOf: (filename) => filename,
    supportsDocumentChanges: true,
    canCreateFiles: true,
    failureHandling: undefined,
  };
}

const problems: string[] = [];
const options = { onProblem: (message: string) => problems.push(message) };

test('editor file URIs ignore scheme casing and open and saved text share the UTF-8 byte cap', (context) => {
  const root = tempDirectory(context, 'loadwise-paths-');
  const filename = path.join(root, 'orders.ts');
  const url = pathToFileURL(filename).href;
  assert.equal(filenameOf(url.replace(/^file:/, 'FiLe:')), filename);
  assert.equal(filenameOf(url.replace(/^file:/, 'other:')), undefined);
  const text = 'é';
  fs.writeFileSync(filename, text);
  for (const open of [text, undefined]) {
    assert.equal(readEditorSnapshotText(open, filename, 1), undefined);
    assert.equal(readEditorSnapshotText(open, filename, 2), text);
  }
});

test('an in-memory report snapshot supports a large dirty source only in its workspace', (context) => {
  const root = tempDirectory(context, 'loadwise-snapshot-');
  const nested = path.join(root, 'pkg');
  fs.mkdirSync(nested);
  const filename = path.join(root, 'orders.ts');
  const text = 'one();\n//' + 'a'.repeat(5 * 1024 * 1024);
  fs.writeFileSync(filename, text);
  const saved = createEditorDocument(filename, text, { version: 1 });
  const report = [{ file: 'orders.ts', line: 1, column: 1, ruleId: 'array-repeated-membership', message: 'Repeated.' }];
  const entries = buildDiagnostics(root, 'loadwise perf', report, { documentFor: () => saved });
  const dirty = createEditorDocument(filename, '// header\n' + text, { version: 2, isDirty: true });
  const position = { line: 1, character: 1 };
  assert.ok(hoverFor(dirty, entries, position, root));
  assert.equal(hoverFor(dirty, entries, position, nested), undefined);

  const afterSave = createEditorDocument(filename, dirty.getText(), { version: 2 });
  const republished = buildDiagnostics(root, 'loadwise perf', report, { documentFor: () => afterSave });
  assert.equal(republished[0].diagnostic.range.start.line, position.line);
  assert.ok(hoverFor(afterSave, republished, position, root));
  assert.equal(hoverFor(afterSave, republished, { line: 0, character: 1 }, root), undefined);
  const newReport = [{ ...report[0], line: 2 }];
  const fresh = buildDiagnostics(root, 'loadwise perf', newReport, { documentFor: () => afterSave });
  assert.equal(fresh[0].diagnostic.range.start.line, position.line);
});

test('retained diagnostics withhold ambiguous duplicate lines on insertion and deletion', (context) => {
  const root = tempDirectory(context, 'loadwise-duplicate-line-');
  const filename = path.join(root, 'orders.ts');
  const stable = 'stable();';
  const repeated = 'repeated();';
  for (const [before, after] of [
    [
      [repeated, stable],
      [repeated, repeated, stable],
    ],
    [
      [repeated, repeated, stable],
      [repeated, stable],
    ],
  ]) {
    fs.writeFileSync(filename, before.join('\n'));
    const saved = createEditorDocument(filename, before.join('\n'), { version: 1 });
    const report = before.map((message, index) => ({
      file: 'orders.ts',
      line: index + 1,
      column: 1,
      ruleId: 'array-repeated-membership',
      message,
    }));
    const initial = buildDiagnostics(root, 'loadwise perf', report, { documentFor: () => saved });
    const dirty = createEditorDocument(filename, after.join('\n'), { version: 2, isDirty: true });
    const republished = buildDiagnostics(root, 'loadwise perf', report, { documentFor: () => dirty });
    assert.deepEqual(
      republished.map(({ diagnostic }) => diagnostic.range.start.line),
      [after.length - 1],
    );
    assert.equal(hoverFor(dirty, initial, { line: 0, character: 1 }, root), undefined);
    assert.ok(hoverFor(dirty, initial, { line: after.length - 1, character: 1 }, root));
  }
});

test('quick fixes exclude the next line when a selection ends at its first column', () => {
  const root = path.resolve('workspace');
  const file = 'orders.ts';
  const document = createEditorDocument(path.join(root, file), 'first();\nsecond();');
  const workspace = { ...diskWorkspace(root), documentFor: () => document };
  const report = [{ file, line: 2, column: 1, ruleId: 'array-repeated-membership', message: 'Repeated.' }];
  const [entry] = buildDiagnostics(root, 'loadwise perf', report, workspace);
  const textDocument = { uri: entry.uri };
  for (const diagnostics of [[], [entry.diagnostic]]) {
    const actions = (startLine: number, endCharacter: number) => {
      const range = { start: { line: startLine, character: 0 }, end: { line: 1, character: endCharacter } };
      return codeActions([entry], { textDocument, range, context: { diagnostics } }, workspace, root);
    };
    assert.deepEqual(actions(0, 0), []);
    assert.ok(actions(0, 1).length);
    assert.ok(actions(1, 0).length);
  }
});

test('a hover follows the flagged token after an unsaved indentation change', (context) => {
  const root = tempDirectory(context, 'loadwise-indent-');
  const filename = path.join(root, 'orders.ts');
  const before = 'values.includes(item);';
  fs.writeFileSync(filename, before);
  const saved = createEditorDocument(filename, before, { version: 1 });
  const report = [{ file: 'orders.ts', line: 1, column: 8, ruleId: 'array-repeated-membership', message: 'Repeated.' }];
  const entries = buildDiagnostics(root, 'loadwise perf', report, { documentFor: () => saved });
  const dirty = createEditorDocument(filename, '    ' + before, { version: 2, isDirty: true });
  const hover = hoverFor(dirty, entries, { line: 0, character: 12 }, root);
  assert.equal(hover?.range.start.character, 11);
  assert.equal(hoverFor(dirty, entries, { line: 0, character: 5 }, root), undefined);
});

test('an alternate dependency directory spelling is ignored only on an equivalent filesystem path', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  fs.mkdirSync(path.join(root, 'node_modules'));
  const alternate = path.join(root, 'NODE_MODULES');
  const aliases = fs.existsSync(alternate);
  if (!aliases) fs.mkdirSync(alternate);
  assert.equal(classifyChange(root, path.join(alternate, 'demo.ts')), aliases ? 'ignored' : 'source');
  assert.equal(classifyChange(root, path.join(root, 'node_modules', 'demo.ts')), 'ignored');
  const config = path.join(root, 'tsconfig.json');
  const upperConfig = path.join(root, 'TSCONFIG.JSON');
  fs.writeFileSync(config, '{}');
  if (!aliases) {
    assert.equal(classifyChange(root, upperConfig, '', true), 'ignored');
  }
  fs.unlinkSync(config);
  assert.equal(classifyChange(root, upperConfig, '', true), aliases ? 'config' : 'ignored');
});

test('a deleted config spelling is ignored when the directory holds no evidence of case folding', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  assert.equal(classifyChange(root, path.join(root, 'TSCONFIG.JSON'), '', true), 'ignored');
});

test('a separately listed alias symlink is not evidence of case folding', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  fs.writeFileSync(path.join(root, 'README'), 'x');
  try {
    fs.symlinkSync(path.join(root, 'README'), path.join(root, 'readme'), 'file');
  } catch {
    return; // Case-folding filesystem or no symlink rights: the alias cannot exist.
  }
  assert.equal(classifyChange(root, path.join(root, 'TSCONFIG.JSON'), '', true), 'ignored');
});

test('a separately listed alias symlink is not the configured project file', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const configured = path.join(root, 'tsconfig.json');
  fs.writeFileSync(configured, '{}');
  try {
    fs.symlinkSync(configured, path.join(root, 'TSCONFIG.JSON'), 'file');
  } catch {
    return; // Case-folding filesystem or no symlink rights: the alias cannot exist.
  }
  assert.equal(classifyChange(root, path.join(root, 'TSCONFIG.JSON'), 'tsconfig.json'), 'ignored');
});

test('dirty related locations without a known saved snapshot leave the primary finding available', (context) => {
  const root = tempDirectory(context, 'loadwise-related-');
  const filename = path.join(root, 'orders.ts');
  const related = path.join(root, 'large.ts');
  fs.writeFileSync(filename, 'run();');
  fs.writeFileSync(related, 'same();\n');
  fs.truncateSync(related, 5 * 1024 * 1024);
  fs.mkdirSync(path.join(root, 'directory'));
  const skipped = new Set([related, path.join(root, 'directory')]);
  const diagnostics = buildDiagnostics(
    root,
    'loadwise maint',
    [
      {
        file: 'orders.ts',
        line: 1,
        column: 1,
        ruleId: 'duplicate-implementation',
        message: 'Similar.',
        related: [...skipped].map((file) => ({ file: path.basename(file), line: 1, column: 1 })),
      },
    ],
    {
      documentFor: (file) =>
        skipped.has(file)
          ? createEditorDocument(file, 'same();\nchanged();', { version: 1, isDirty: true })
          : readDiskDocument(file),
      savedDocumentFor: (file) => readDiskDocument(file, 4 * 1024 * 1024),
    },
  );
  assert.equal(diagnostics.length, 1);
  assert.deepEqual(diagnostics[0].diagnostic.relatedInformation, []);
});

test('dismissal casing follows the actual filesystem and keeps the original display spelling', async (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const original = { file: path.join(root, 'Orders.ts'), ruleId: 'rule' };
  const alternate = { ...original, file: path.join(root, 'orders.ts') };
  fs.writeFileSync(original.file, '');
  const aliases = fs.existsSync(alternate.file);
  if (!aliases) fs.writeFileSync(alternate.file, 'distinct');
  const dismissals = createDismissals(root, options);
  await dismissals.add(original);
  assert.equal(dismissals.has(alternate), aliases);
  await dismissals.add(alternate);
  dismissals.reload();
  assert.equal(dismissals.entries().length, aliases ? 1 : 2);
  assert.equal(dismissals.entries()[0].file, original.file);
  assert.equal(dismissals.has(alternate), true);
  const alternateStore = path.join(root, dismissalsPath.toUpperCase());
  assert.equal(classifyChange(root, alternateStore), aliases ? 'dismissals' : 'ignored');
  await dismissals.remove([alternate]);
  dismissals.reload();
  assert.equal(dismissals.has(original), !aliases);
  if (aliases) {
    fs.unlinkSync(alternateStore);
    assert.equal(classifyChange(root, alternateStore), 'dismissals');
  }
});

test('a deleted project config spelled like the dismissals store stays a config', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const projectFile = path.join(root, dismissalsPath.toUpperCase());
  assert.equal(classifyChange(root, projectFile, path.relative(root, projectFile)), 'config');
});

test('dismissal rename retries yield and merge edits made during the wait', async (context) => {
  const root = tempDirectory(context, 'loadwise-dismiss-rename-');
  const stored = path.join(root, dismissalsPath);
  const file = path.join(root, 'a.ts');
  const store = createDismissals(root, options);
  const rename = fs.renameSync;
  let attempts = 0;
  context.mock.method(fs, 'renameSync', (from: string, to: string) => {
    if (to === stored && attempts++ === 0) {
      setTimeout(() => fs.writeFileSync(stored, JSON.stringify([{ file: 'a.ts', ruleId: 'first' }])), 0);
      throw Object.assign(new Error('busy'), { code: 'EBUSY' });
    }
    rename(from, to);
  });
  await store.add({ file, ruleId: 'second' });
  assert.equal(attempts, 2);
  assert.ok(store.has({ file, ruleId: 'first' }));
  assert.ok(store.has({ file, ruleId: 'second' }));
});

test('dismissals wait out brief contention and recover a dead writer claim', async (context) => {
  const root = tempDirectory(context, 'loadwise-dismiss-retry-');
  const file = path.join(root, 'a.ts');
  const store = createDismissals(root, options);
  const stored = path.join(root, dismissalsPath);
  fs.mkdirSync(path.dirname(stored));
  const claim = (pid: number) => stored + '.reversal-' + pid + '-' + randomUUID() + '.lock';
  const active = claim(process.pid);
  fs.writeFileSync(active, '');
  const competingWrite = setTimeout(() => {
    fs.writeFileSync(stored, JSON.stringify([{ file: 'a.ts', ruleId: 'first' }]));
    fs.unlinkSync(active);
  }, 5);
  try {
    await store.add({ file, ruleId: 'second' });
  } finally {
    clearTimeout(competingWrite);
  }
  assert.equal(store.has({ file, ruleId: 'first' }), true);
  const exited = spawnSync(process.execPath, ['-e', ''], { windowsHide: true });
  assert.equal(exited.status, 0);
  const abandoned = claim(exited.pid);
  fs.writeFileSync(abandoned, '');
  await store.add({ file, ruleId: 'third' });
  assert.equal(fs.existsSync(abandoned), false);
  assert.equal(store.entries().length, 3);
  const legacy = stored + '.lock';
  fs.writeFileSync(legacy, '');
  await assert.rejects(store.add({ file, ruleId: 'fourth' }), /old dismissal lock/);
  assert.equal(fs.existsSync(legacy), true);
  assert.equal(store.entries().length, 3);
});

test('independent dismissal writers preserve unrelated entries when add and remove overlap', async (context) => {
  const root = tempDirectory(context, 'loadwise-dismiss-race-');
  const file = path.join(root, 'a.ts');
  const entry = (ruleId: string) => ({ file, ruleId });
  const store = createDismissals(root, options);
  await store.add(entry('original'));
  // The store reads the resolved path; on macOS the temp directory is a symlink (/var -> /private/var).
  const filename = fs.realpathSync(path.join(root, dismissalsPath));
  const open = fs.openSync;
  let competitor: 'add' | 'remove' | undefined;
  const concurrent = (operation: string) =>
    spawnSync(
      process.execPath,
      [
        '--input-type=module',
        '-e',
        `
    import {createDismissals} from ${JSON.stringify(import.meta.resolve('../../lib/editor/dismissals.js'))};
    const root = ${JSON.stringify(root)};
    const store = createDismissals(root, {onProblem: (message) => { throw new Error(message) }});
    const entry = ${JSON.stringify(entry('original'))};
    try {
      if (${JSON.stringify(operation)} === 'remove') await store.remove([entry]);
      else await store.add({...entry,ruleId:'concurrent'});
    } catch (error) { console.error(error.message); process.exitCode=1; }
  `,
      ],
      { encoding: 'utf8', windowsHide: true },
    );
  context.mock.method(fs, 'openSync', (...args: Parameters<typeof open>) => {
    if (args[0] === filename && competitor) {
      const second = concurrent(competitor);
      competitor = undefined;
      assert.equal(second.status, 1, second.stderr);
      assert.match(second.stderr, /Retry after the other editor finishes/);
    }
    return open(...args);
  });
  for (const operation of ['add', 'remove'] as const) {
    competitor = operation;
    await store.add(entry(operation));
    assert.equal(competitor, undefined);
    const retry = concurrent(operation);
    assert.equal(retry.status, 0, retry.stderr);
  }
  store.reload();
  assert.deepEqual(
    store
      .entries()
      .map((item) => item.ruleId)
      .sort(),
    ['add', 'concurrent', 'remove'],
  );
});

test('a dismissal file that does not parse is reported and never overwritten', async (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const stored = path.join(root, dismissalsPath);
  fs.mkdirSync(path.dirname(stored));
  fs.writeFileSync(stored, '[{"file": "a.ts", "ruleId": "x"},');
  problems.length = 0;
  const dismissals = createDismissals(root, options);
  assert.match(problems.join(), /dismissed\.json .* cannot be read/);
  await assert.rejects(dismissals.add({ file: path.join(root, 'a.ts'), ruleId: 'y' }), /left unchanged/);
  assert.equal(fs.readFileSync(stored, 'utf8'), '[{"file": "a.ts", "ruleId": "x"},');
  assert.equal(dismissals.has({ file: path.join(root, 'a.ts'), ruleId: 'y' }), false);
});

test('a hand-written dismissal leaves protected findings visible', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const stored = path.join(root, dismissalsPath);
  fs.mkdirSync(path.dirname(stored));
  const protectedRules = [
    'file-placement',
    'folder-boundary',
    'data-access-boundary',
    'query-mutates-state',
    'pg-transaction-on-pool',
    'prisma-scope-unverified',
    'drizzle-scope-unverified',
    'prisma-transaction-client-escape',
    'typeorm-transaction-client-escape',
    'orm-transaction-client-escape',
    'prisma-read-modify-write',
  ];
  const allowed = 'await-in-loop';
  fs.writeFileSync(stored, JSON.stringify([...protectedRules, allowed].map((ruleId) => ({ file: 'a.ts', ruleId }))));
  const dismissals = createDismissals(root, { onProblem: assert.fail });
  const file = path.join(root, 'a.ts');
  for (const ruleId of protectedRules) assert.equal(dismissals.has({ file, ruleId }), false, ruleId);
  assert.equal(dismissals.has({ file, ruleId: allowed }), true);
});

test('legacy absolute paths must stay inside the folder and occurrence markers cannot be empty', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const stored = path.join(root, dismissalsPath);
  fs.mkdirSync(path.dirname(stored));
  const file = path.join(root, 'a.ts');
  const entry = { file, ruleId: 'x', lineText: '', occurrence: '1/1' };
  const messages: string[] = [];
  const store = createDismissals(root, { onProblem: (message) => messages.push(message) });
  fs.writeFileSync(stored, JSON.stringify([entry]));
  store.reload();
  assert.equal(store.has(entry), true);
  fs.writeFileSync(stored, JSON.stringify([{ ...entry, lineText: '\nloadwise-occurrence:2/2#older' }]));
  store.reload();
  assert.deepEqual(store.entries(), [entry], 'an explicit occurrence overrides a nonempty embedded marker');
  for (const invalid of [
    { ...entry, file: path.join(root, '..', 'a.ts') },
    { ...entry, occurrence: '' },
    { file, ruleId: 'x', lineText: 'a();\nloadwise-occurrence:' },
    { ...entry, lineText: 'a();\nloadwise-occurrence:' },
  ]) {
    fs.writeFileSync(stored, JSON.stringify([invalid]));
    store.reload();
    assert.deepEqual(store.entries(), []);
  }
  assert.equal(messages.length, 4);
});

test('a malformed dismissal cannot broaden its scope or leave partial decisions active', async (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const messages: string[] = [];
  const dismissals = createDismissals(root, { onProblem: (message) => messages.push(message) });
  const entry = { file: path.join(root, 'a.ts'), ruleId: 'x' };
  await dismissals.add(entry);
  const stored = path.join(root, dismissalsPath);
  fs.writeFileSync(
    stored,
    JSON.stringify([
      { file: 'a.ts', ruleId: 'x' },
      { file: 'a.ts', ruleId: 'y', lineText: false },
    ]),
  );
  dismissals.reload();
  assert.deepEqual(dismissals.entries(), []);
  assert.match(messages.join(), /dismissed\.json/);
  await assert.rejects(dismissals.add(entry), /left unchanged/);
});

test('a reload of a broken dismissal file restores the diagnostics', async (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const dismissals = createDismissals(root, options);
  const entry = { file: path.join(root, 'a.ts'), ruleId: 'x', lineText: 'a();' };
  await dismissals.add(entry);
  fs.writeFileSync(path.join(root, dismissalsPath), '{');
  dismissals.reload();
  assert.equal(dismissals.has(entry), false);
});

test('a directory at the dismissal path is reported and restores diagnostics', async (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const stored = path.join(root, dismissalsPath);
  const messages: string[] = [];
  const dismissals = createDismissals(root, { onProblem: (message) => messages.push(message) });
  const entry = { file: path.join(root, 'a.ts'), ruleId: 'x' };
  await dismissals.add(entry);
  fs.unlinkSync(stored);
  fs.mkdirSync(stored);

  dismissals.reload();
  assert.match(messages.join(), /dismissed\.json .* must be a regular file/);
  assert.equal(dismissals.has(entry), false);
  await assert.rejects(dismissals.remove([entry]), /must be a regular file.*left unchanged/);
  assert.equal(fs.statSync(stored).isDirectory(), true);
});

test('a failed dismissal write leaves the shown dismissals unchanged', async (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  // A file where the .loadwise folder should be makes the write fail.
  fs.writeFileSync(path.join(root, '.loadwise'), '');
  const dismissals = createDismissals(root, options);
  const entry = { file: path.join(root, 'a.ts'), ruleId: 'x' };
  await assert.rejects(dismissals.add(entry));
  assert.equal(dismissals.has(entry), false);
  assert.deepEqual(dismissals.entries(), []);
});

test('a dismissal file larger than the limit is not parsed', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const stored = path.join(root, dismissalsPath);
  fs.mkdirSync(path.dirname(stored));
  const entry = JSON.stringify({ file: 'a.ts', ruleId: 'x', lineText: 'a'.repeat(1000) });
  fs.writeFileSync(stored, '[' + Array.from({ length: 5000 }, () => entry).join(',') + ']');
  problems.length = 0;
  const dismissals = createDismissals(root, options);
  assert.deepEqual(dismissals.entries(), []);
  assert.match(problems.join(), /larger than 4 MB/);
});

test('a dismissal file that grows beyond the limit during a read is rejected', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const stored = path.join(root, dismissalsPath);
  fs.mkdirSync(path.dirname(stored));
  fs.writeFileSync(stored, '[]');
  const originalStat = fs.fstatSync;
  context.mock.method(
    fs,
    'fstatSync',
    (descriptor: number, options: fs.StatOptions) => {
      const observed = originalStat(descriptor, options);
      fs.appendFileSync(stored, ' '.repeat(4 * 1024 * 1024));
      return observed;
    },
    { times: 1 },
  );
  const messages: string[] = [];
  createDismissals(root, { onProblem: (message) => messages.push(message) });
  assert.match(messages.join(), /larger than 4 MB/);
});

test('a linked dismissal file cannot overwrite another JSON file in the workspace', async (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const stored = path.join(root, dismissalsPath);
  const target = path.join(root, 'other.json');
  fs.mkdirSync(path.dirname(stored));
  fs.writeFileSync(target, '[]');
  try {
    fs.symlinkSync(target, stored, 'file');
  } catch (error) {
    if (process.platform !== 'win32' || errorCode(error) !== 'EPERM') throw error;
    // A junction exercises realTarget's dangling-link resolution on Windows without symlink privileges.
    fs.symlinkSync(target, stored, 'junction');
  }
  const dismissals = createDismissals(root, options);
  await assert.rejects(dismissals.add({ file: path.join(root, 'a.ts'), ruleId: 'x' }), /symbolic link/);
  assert.equal(fs.readFileSync(target, 'utf8'), '[]');
  assert.ok(fs.lstatSync(stored).isSymbolicLink());
});

test('a .loadwise link that leaves the workspace folder is never written through', async (context) => {
  const base = tempDirectory(context, 'loadwise-writes-');
  const root = path.join(base, 'shop');
  const outside = path.join(base, 'outside');
  fs.mkdirSync(root);
  fs.mkdirSync(outside);
  linkFolder(outside, path.join(root, '.loadwise'));
  const dismissals = createDismissals(root, options);
  await assert.rejects(dismissals.add({ file: path.join(root, 'a.ts'), ruleId: 'x' }), /outside the workspace/);
  assert.deepEqual(fs.readdirSync(outside), []);
});

test('a fix that writes through a link out of the workspace folder is dropped', (context) => {
  const base = tempDirectory(context, 'loadwise-writes-');
  const root = path.join(base, 'shop');
  const outside = path.join(base, 'outside');
  fs.mkdirSync(root);
  fs.mkdirSync(outside);
  fs.writeFileSync(path.join(outside, 'orders.ts'), 'one();\n');
  fs.writeFileSync(path.join(root, 'orders.ts'), 'one();\n');
  linkFolder(outside, path.join(root, 'linked'));
  const finding = (file: string) => ({
    file: 'orders.ts',
    line: 1,
    column: 1,
    ruleId: 'array-repeated-membership',
    message: 'Slow.',
    fix: { changes: [{ file, line: 1, before: 'one();', after: 'ONE();' }] },
  });
  const [inside, linked, created] = buildDiagnostics(
    root,
    'loadwise perf',
    [finding('orders.ts'), finding('linked/orders.ts'), finding('linked/new/created.sql')],
    { documentFor: readDiskDocument },
  );
  assert.ok(inside.anchor.fix);
  assert.equal(linked.anchor.fix, undefined);
  assert.equal(created.anchor.fix, undefined);
});

test('direct and bulk edits recheck cached targets after a directory link changes', (context) => {
  const base = tempDirectory(context, 'loadwise-relinked-fix-');
  const root = path.join(base, 'shop');
  const inside = path.join(root, 'src');
  const outside = path.join(base, 'other');
  const link = path.join(root, 'linked');
  fs.mkdirSync(inside, { recursive: true });
  fs.mkdirSync(outside);
  for (const directory of [root, inside, outside]) fs.writeFileSync(path.join(directory, 'orders.ts'), 'one();\n');
  linkFolder(inside, link);
  const finding = (file: string, create = false) => ({
    file: 'orders.ts',
    line: 1,
    column: 1,
    ruleId: 'array-repeated-membership',
    message: 'Slow.',
    fix: {
      changes: [{ file, line: 1, before: create ? '' : 'one();', after: 'ONE();', ...(create && { create: true }) }],
    },
  });
  const report = [finding('linked/orders.ts'), finding('linked/new/created.ts', true), finding('orders.ts')];
  const publish = () => buildDiagnostics(root, 'loadwise perf', report, { documentFor: readDiskDocument });
  const workspace = diskWorkspace(root);
  const [initial, created, safe] = publish();
  assert.ok(initial.anchor.fix && created.anchor.fix && safe.anchor.fix);
  const prepared = fixEdit(initial.anchor.fix, workspace);
  assert.ok(prepared.edit);
  assert.equal(targetError(prepared, workspace), undefined);
  const linked = path.join(link, 'orders.ts');
  const open = createEditorDocument(linked, 'one();\n', { version: 7 });
  const buffered = fixEdit(initial.anchor.fix, { ...workspace, documentFor: () => open });
  const change = buffered.edit?.documentChanges?.[0];
  assert.ok(change && 'textDocument' in change);
  assert.deepEqual(change.textDocument, { uri: workspace.uriFor(linked), version: 7 });
  assert.equal(fixAllEdit([initial.anchor.fix, created.anchor.fix], workspace).applied, 2);

  fs.unlinkSync(link);
  linkFolder(outside, link);
  assert.match(String(targetError(prepared, workspace)), /target changed/);
  const [cached] = publish();
  assert.equal(cached.anchor.fix, initial.anchor.fix);
  const actions = codeActions(
    [cached],
    {
      textDocument: { uri: cached.uri },
      range: cached.diagnostic.range,
      context: { diagnostics: [cached.diagnostic], only: ['quickfix', fixAllKind] },
    },
    workspace,
    root,
  );
  const apply = actions.find((action) => action.title.startsWith('Apply fix:'));
  assert.ok(apply);
  assert.match(String(apply.disabled?.reason), /outside the workspace/);
  assert.equal(
    actions.some((action) => action.edit || action.kind === fixAllKind),
    false,
  );
  assert.match(String(fixEdit(created.anchor.fix, workspace).error), /outside the workspace/);
  const bulk = fixAllEdit([safe.anchor.fix, initial.anchor.fix], workspace);
  assert.equal(bulk.applied, 0);
  assert.deepEqual(bulk.edit.documentChanges, []);
});

test('direct and bulk edits discard a plan if its directory link changes during planning', (context) => {
  const base = tempDirectory(context, 'loadwise-fix-target-');
  const root = path.join(base, 'project');
  const source = path.join(root, 'src');
  const link = path.join(root, 'linked');
  const filename = path.join(link, 'orders.ts');
  const fix: WorkspaceFix = {
    changes: [{ file: 'linked/orders.ts', filename, line: 1, before: 'one();', after: 'ONE();' }],
    note: undefined,
    requiresReview: false,
  };
  fs.mkdirSync(source, { recursive: true });
  fs.writeFileSync(path.join(source, 'orders.ts'), 'one();\n');
  const workspace = diskWorkspace(root);
  for (const destination of [path.join(base, 'other'), path.join(root, 'alternate')]) {
    fs.mkdirSync(destination);
    fs.writeFileSync(path.join(destination, 'orders.ts'), 'one();\n');
    workspace.documentFor = (file, diskFile) => {
      assert.equal(file, filename);
      assert.equal(diskFile, fs.realpathSync.native(filename));
      fs.unlinkSync(link);
      linkFolder(destination, link);
      return readDiskDocument(diskFile);
    };
    linkFolder(source, link);
    assert.match(String(fixEdit(fix, workspace).error), /target changed/);
    fs.unlinkSync(link);
    linkFolder(source, link);
    const bulk = fixAllEdit([fix], workspace);
    assert.equal(bulk.applied, 0);
    assert.deepEqual(bulk.edit.documentChanges, []);
    fs.unlinkSync(link);
  }
});

test('a dirty deleted target makes its fix stale without throwing', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const filename = path.join(root, 'gone.ts');
  const workspace = diskWorkspace(root);
  workspace.documentFor = () => createEditorDocument(filename, 'one();', { isDirty: true });
  const fix: WorkspaceFix = {
    changes: [{ file: 'gone.ts', filename, line: 1, before: 'one();', after: 'two();' }],
    note: undefined,
    requiresReview: false,
  };
  assert.match(String(fixEdit(fix, workspace).error), /changed since the last scan/);
  assert.equal(fixAllEdit([fix], workspace).applied, 0);
});

test('a snapshot-only link cannot read beyond the workspace during fix planning', (context) => {
  const base = tempDirectory(context, 'loadwise-writes-');
  const root = path.join(base, 'root');
  const other = path.join(base, 'other');
  fs.mkdirSync(root);
  fs.mkdirSync(other);
  linkFolder(other, path.join(root, 'link'));
  const filename = path.join(root, 'main.ts');
  fs.writeFileSync(filename, 'one();');
  const workspace = diskWorkspace(root);
  let reads = 0;
  workspace.snapshotText = () => {
    reads++;
    return 'test';
  };
  const fix: WorkspaceFix = {
    changes: [{ file: 'main.ts', filename, line: 1, before: 'one();', after: 'two();' }],
    note: undefined,
    requiresReview: false,
    sourceSnapshot: { files: [path.join(root, 'link', 'other.ts')], hash: '0'.repeat(64) },
  };
  assert.equal(fixAllEdit([fix], workspace).applied, 0);
  assert.equal(reads, 0);
});

test('a fix whose own changes touch the same lines is refused', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const filename = path.join(root, 'orders.ts');
  fs.writeFileSync(filename, 'one();\ntwo();\n');
  const change = (after: string) => ({ file: 'orders.ts', filename, line: 1, before: 'one();', after });
  const fix: WorkspaceFix = { changes: [change('ONE();'), change('UNO();')], note: undefined, requiresReview: false };
  assert.match(String(fixEdit(fix, diskWorkspace(root)).error), /same lines twice/);
  assert.equal(fixAllEdit([fix], diskWorkspace(root)).applied, 0);
});

test('fix all plans repeated edits against one document version and refreshes it on the next request', (context) => {
  const root = tempDirectory(context, 'loadwise-fix-plan-');
  const file = 'orders.ts';
  const filename = path.join(root, file);
  const lines = ['one();', 'two();', 'three();'];
  const saved = lines.join('\r\n');
  fs.writeFileSync(filename, saved);
  const fixes = lines.map((before, index) => ({
    changes: [{ file, filename, line: index + 1, before, after: before.toUpperCase() }],
    requiresReview: false,
    note: undefined,
  }));
  let reads = 0;
  let document = createEditorDocument(filename, '// header\r\n' + saved, { version: 2, isDirty: true });
  const workspace = {
    ...diskWorkspace(root),
    documentFor: () => {
      reads++;
      return document;
    },
  };
  const first = fixAllEdit(fixes, workspace);
  assert.equal(first.applied, 3);
  assert.equal(reads, 1);
  const [change] = first.edit.documentChanges ?? [];
  assert.ok(change && 'edits' in change);
  assert.equal(change.textDocument.version, 2);
  assert.deepEqual(
    change.edits.map(({ range }) => range.start.line),
    [1, 2, 3],
  );

  document = createEditorDocument(filename, saved.replace('one();', 'different();'), { version: 3, isDirty: true });
  const refreshed = fixAllEdit(fixes, workspace);
  assert.equal(refreshed.applied, 2);
  assert.equal(refreshed.skipped, 1);
  assert.equal(reads, 2);
});

test('dirty editor fixes reject ambiguous copies on either side of a separate change', (context) => {
  const root = tempDirectory(context, 'loadwise-dirty-copies-');
  const file = 'orders.ts';
  const filename = path.join(root, file);
  const target = 'save();';
  for (const [saved, line, live, expectedLine] of [
    // Inserting a second copy after the target can make the suffix line up with the new copy.
    [['start();', target, 'end();'], 2, ['changed();', target, target, 'end();'], undefined],
    // Deleting the first copy can leave the second at the original row in the common prefix.
    [[target, target, 'end();'], 1, [target, 'changed();'], undefined],
    [['start();', target, 'end();'], 2, ['log();', 'log();', target, 'end();'], 3],
    [[target, 'end();'], 1, [target, 'log();', 'log();'], 1],
    [[target, 'start();', target], 3, [target, 'changed();', target], 3],
  ] as const) {
    fs.writeFileSync(filename, saved.join('\n'));
    const fix: WorkspaceFix = {
      changes: [{ file, filename, line, before: target, after: 'batch();' }],
      requiresReview: false,
      note: undefined,
    };
    assert.equal(fixAllEdit([fix], diskWorkspace(root)).applied, 1);
    const dirty = createEditorDocument(filename, live.join('\n'), { version: 2, isDirty: true });
    const workspace = { ...diskWorkspace(root), documentFor: () => dirty };
    const original = createEditorDocument(filename, saved.join('\n'), { version: 1 });
    const report = [{ file, line, column: 1, ruleId: 'array-repeated-membership', message: 'Repeated.', fix }];
    const initial = buildDiagnostics(root, 'loadwise perf', report, { documentFor: () => original });
    const retained = buildDiagnostics(root, 'loadwise perf', report, { documentFor: () => dirty });
    const lenses = codeLenses(initial, workspace.uriFor(filename), dirty, root);
    const individual = fixEdit(fix, workspace);
    const bulk = fixAllEdit([fix], workspace);
    if (expectedLine === undefined) {
      assert.match(String(individual.error), /changed since the last scan/);
      assert.equal(bulk.applied, 0);
      assert.deepEqual(retained, []);
      assert.deepEqual(lenses, []);
      continue;
    }
    assert.equal(retained[0].diagnostic.range.start.line, expectedLine - 1);
    assert.equal(lenses[0].range.start.line, expectedLine - 1);
    const change = individual.edit?.documentChanges?.[0];
    assert.ok(change && 'edits' in change);
    assert.equal(change.edits[0].range.start.line, expectedLine - 1);
    assert.equal(bulk.applied, 1);
    assert.deepEqual(bulk.edit, individual.edit);
  }
});

test('a multiline edit refuses a duplicated last line even when its first line still maps', (context) => {
  const root = tempDirectory(context, 'loadwise-multiline-');
  const file = 'orders.ts';
  const filename = path.join(root, file);
  const before = 'if (ready)\n  await save();';
  const saved = before + '\ncommit();';
  fs.writeFileSync(filename, saved);
  const fix = {
    changes: [{ file, filename, line: 1, before, after: 'if (ready) await saveAll();' }],
    requiresReview: false,
    note: undefined,
  };
  const duplicate = createEditorDocument(filename, before + '\n  await save();\ncommit();', {
    version: 2,
    isDirty: true,
  });
  const workspace = { ...diskWorkspace(root), documentFor: () => duplicate };
  assert.match(String(fixEdit(fix, workspace).error), /changed since the last scan/);
  assert.equal(fixAllEdit([fix], workspace).applied, 0);
});

test('first-line fixes follow the client view of a UTF-8 BOM without adding or deleting the mark', (context) => {
  const root = tempDirectory(context, 'loadwise-bom-fix-');
  const file = 'orders.ts';
  const filename = path.join(root, file);
  const mark = '\uFEFF';
  const before = 'load();';
  const after = 'batch();';
  fs.writeFileSync(filename, mark + before + '\r\nnext();');
  const workspace = diskWorkspace(root);
  assert.equal(workspace.documentFor(filename)?.lineAt(0).text, before);
  for (const reportedMark of ['', mark]) {
    const fix: WorkspaceFix = {
      changes: [{ file, filename, line: 1, before: reportedMark + before, after: reportedMark + after }],
      note: undefined,
      requiresReview: false,
    };
    const dirtyFix = (text: string) => {
      const document = createEditorDocument(filename, text, { version: 2, isDirty: true });
      return fixEdit(fix, { ...workspace, documentFor: () => document });
    };
    for (const visibleMark of ['', mark]) {
      const result = dirtyFix(visibleMark + before + '\r\nchanged();');
      const change = result.edit?.documentChanges?.[0];
      assert.ok(change && 'edits' in change);
      assert.deepEqual(change.edits, [
        {
          range: {
            start: { line: 0, character: visibleMark.length },
            end: { line: 0, character: visibleMark.length + before.length },
          },
          newText: after,
        },
      ]);
    }
    const shifted = dirtyFix('// header\r\n' + before + '\r\nnext();').edit?.documentChanges?.[0];
    assert.ok(shifted && 'edits' in shifted);
    assert.equal(shifted.edits[0].range.start.line, 1);
    assert.match(String(dirtyFix('edited();\r\nnext();').error), /changed since the last scan/);
  }
});

test('fix all combines only compatible import additions and keeps each statement fix atomic', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const filename = path.join(root, 'orders.ts');
  const sourceImport = "import { x } from './pkg';";
  const names = (bindings: string) => 'import { ' + bindings + " } from './pkg';";
  fs.writeFileSync(filename, [sourceImport, 'one();', 'two();'].join('\n'));
  const fix = (afterImport: string, line: number, before: string, after: string): WorkspaceFix => ({
    changes: [
      { filename, file: 'orders.ts', line: 1, before: sourceImport, after: afterImport },
      { filename, file: 'orders.ts', line, before, after },
    ],
    note: undefined,
    requiresReview: false,
  });
  const first = fix(names('x, a'), 2, 'one();', 'a();');
  const second = fix(names('x, b'), 3, 'two();', 'b();');
  const combined = fixAllEdit([first, second], diskWorkspace(root));
  assert.equal(combined.applied, 2);
  const changes = combined.edit.documentChanges ?? [];
  assert.equal(changes.length, 1);
  assert.ok('edits' in changes[0]);
  assert.deepEqual(
    changes[0].edits.map((edit) => 'newText' in edit && edit.newText),
    [names('x, a, b'), 'a();', 'b();'],
  );
  for (const conflict of [
    fix(names('x, b as a'), 3, 'two();', 'other();'),
    fix(names('b'), 3, 'two();', 'other();'),
    fix("import { x, b } from './other';", 3, 'two();', 'other();'),
    fix(names('x, b'), 2, 'one();', 'other();'),
  ]) {
    const result = fixAllEdit([first, conflict], diskWorkspace(root));
    assert.equal(result.applied, 1);
    assert.equal(result.skipped, 1);
    assert.deepEqual(result.edit, fixEdit(first, diskWorkspace(root)).edit);
  }
  fs.writeFileSync(filename, [names('renamed'), 'one();', 'two();'].join('\n'));
  assert.equal(fixAllEdit([first, second], diskWorkspace(root)).applied, 0);
});

test('new files come before the edits of existing ones, and their missing folders are listed', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const filename = path.join(root, 'orders.ts');
  fs.writeFileSync(filename, 'one();\n');
  const created = path.join(root, 'migrations', 'v1', '001.sql');
  const fix: WorkspaceFix = {
    changes: [
      { file: 'orders.ts', filename, line: 1, before: 'one();', after: 'ONE();' },
      { file: 'migrations/v1/001.sql', filename: created, line: 1, before: '', after: 'CREATE INDEX;\n', create: true },
    ],
    note: undefined,
    requiresReview: false,
  };
  const result = fixEdit(fix, diskWorkspace(root));
  assert.ok(result.edit, result.error);
  assert.deepEqual(result.createdFiles, [created]);
  assert.deepEqual(
    (result.edit.documentChanges ?? []).map((change) => ('kind' in change ? change.kind : 'edit')),
    ['create', 'edit', 'edit'],
  );
  assert.deepEqual(missingFolders([created]), [path.join(root, 'migrations'), path.join(root, 'migrations', 'v1')]);
});

test('templates, and a project setting with any file name, are inputs that rescan', () => {
  const root = path.resolve('workspace');
  assert.equal(classifyChange(root, path.join(root, 'src', 'App.vue')), 'source');
  assert.equal(classifyChange(root, path.join(root, 'index.html')), 'source');
  assert.equal(classifyChange(root, path.join(root, 'config', 'editor.json')), 'ignored');
  assert.equal(classifyChange(root, path.join(root, 'config', 'editor.json'), 'config/editor.json'), 'config');
  assert.ok(watchedGlobs.some((glob) => path.posix.matchesGlob('App.svelte', glob)));
});

test('Eglot can register the full watcher list and match root and nested inputs', () => {
  assert.equal(watchPatternsFor('Visual Studio Code'), watchedGlobs);
  const globs = watchPatternsFor('Eglot');
  for (const glob of globs) {
    for (const [, alternatives] of glob.matchAll(/\{([^{}]+)\}/g)) {
      assert.ok(!alternatives.includes('[') && !alternatives.includes('*'), glob);
    }
  }
  // Eglot treats a single star as one or more characters.
  const patterns = globs.map((glob) => glob.replaceAll(/(?<!\*)\*(?!\*)/g, '?*'));
  for (const name of [
    'orders.ts',
    'orders.TS',
    'view.HTML.Jinja2',
    'service.YAML',
    '.Loadwise-Rules.json',
    'Jenkinsfile',
    'JENKINSFILE.build',
    'ci.Jenkinsfile',
    '.htaccess',
    'Nginx.conf',
    'httpd.dev.conf.template',
    'conf.d/nested/app.CONF',
    'sites-enabled/web.conf.template',
    'tsconfig.json',
    'jsconfig.json',
    '.env',
    '.ENV',
    'Dockerfile',
    'DOCKERFILE',
    'api.Dockerfile',
    'api.DOCKERFILE',
    'Dockerfile.prod',
    'DockeRfile.prod',
  ]) {
    for (const file of [name, 'packages/app/' + name])
      assert.ok(
        patterns.some((pattern) => path.posix.matchesGlob(file, pattern)),
        file,
      );
  }
});

test('watch globs and source classification agree on template and infrastructure inputs', () => {
  const root = path.resolve('workspace');
  for (const file of [
    'views/page.astro',
    'view.html.jinja',
    'view.htm.j2',
    'view.html.jinja2',
    'pod.yml',
    'deploy/service.yaml',
    'orders.php',
    'orders.rb',
  ]) {
    assert.ok(
      watchedGlobs.some((glob) => path.posix.matchesGlob(file, glob)),
      file,
    );
    for (const deleted of [false, true]) {
      assert.equal(classifyChange(root, path.join(root, file), '', deleted), 'source', file);
    }
  }
  assert.equal(classifyChange(root, path.join(root, 'data.jinja')), 'ignored');
});

test('the files the security checker reads without a config are inputs that rescan', () => {
  const root = path.resolve('workspace');
  for (const name of [
    'Dockerfile',
    'api.Dockerfile',
    '.env',
    '.env.production',
    'docker-compose.yml',
    'compose.yaml',
  ]) {
    assert.equal(classifyChange(root, path.join(root, 'deploy', name)), 'source', name);
    assert.ok(
      watchedGlobs.some((glob) => path.posix.matchesGlob('deploy/' + name, glob)),
      name,
    );
  }
});

test('both Loadwise config spellings are watched config inputs', () => {
  const root = path.resolve('workspace');
  for (const file of [
    'loadwise.config.json',
    'loadwise.config.jsonc',
    'packages/api/loadwise.config.jsonc',
    'api.Loadwise-Rules.JSON',
  ]) {
    assert.ok(
      watchedGlobs.some((glob) => path.posix.matchesGlob(file, glob)),
      file,
    );
    for (const deleted of [false, true]) {
      assert.equal(classifyChange(root, path.join(root, file), '', deleted), 'config', file);
    }
  }
});

test('single and bulk workspace edits preserve invalid disk bytes, including create targets', (context) => {
  const root = tempDirectory(context, 'loadwise-encoded-edit-');
  const safe = path.join(root, 'safe.ts');
  const legacy = path.join(root, 'legacy.ts');
  fs.writeFileSync(safe, 'one();\n');
  fs.writeFileSync(legacy, Buffer.from([0x2f, 0x2f, 0xe9, 0x0a]));
  const fix = (filename: string): WorkspaceFix => ({
    note: undefined,
    requiresReview: false,
    changes: [{ file: path.basename(filename), filename, line: 1, before: 'one();', after: 'two();' }],
  });
  const invalid = fix(legacy);
  assert.match(String(fixEdit(invalid, diskWorkspace(root)).error), /Invalid UTF-8.*legacy\.ts/);
  const create = { ...invalid, changes: invalid.changes.map((change) => ({ ...change, create: true as const })) };
  assert.match(String(fixEdit(create, diskWorkspace(root)).error), /Invalid UTF-8.*legacy\.ts/);
  const bulk = fixAllEdit([fix(safe), invalid], diskWorkspace(root));
  assert.equal(bulk.applied, 0);
  assert.match(String(bulk.error), /Invalid UTF-8.*legacy\.ts/);
  assert.deepEqual(fs.readFileSync(legacy), Buffer.from([0x2f, 0x2f, 0xe9, 0x0a]));
});

test('editor dismissals distinguish repeated statements after reopening and unrelated line shifts', async (context) => {
  const root = tempDirectory(context, 'loadwise-dismiss-occurrence-');
  const file = 'images.tsx';
  const filename = path.join(root, file);
  const ruleId = 'image-missing-alt';
  const common = 'return <img src="icon" />;';
  const distinct = 'return <img src="avatar" />;';
  const source = [common, common, distinct]
    .map((line, index) => 'function Icon' + index + '() {\n  ' + line + '\n}')
    .join('\n');
  let shift = 0;
  function scan() {
    const store = createDismissals(root, options);
    const findings = [8, 5, 2].map((line) => ({ file, ruleId, line: line + shift, column: 3, message: 'Missing alt' }));
    return buildDiagnostics(root, 'loadwise a11y', findings, { documentFor: readDiskDocument, isDismissed: store.has });
  }
  fs.writeFileSync(filename, source);
  const first = scan().find(({ anchor }) => anchor.line === 2);
  assert.ok(first);
  await createDismissals(root, options).add(first.anchor.dismissal);
  assert.deepEqual(
    scan().map(({ anchor }) => anchor.line),
    [8, 5],
  );
  shift = 1;
  fs.writeFileSync(filename, '// Header\n' + source);
  assert.deepEqual(
    scan().map(({ anchor }) => anchor.line),
    [9, 6],
  );

  const stored = path.join(root, dismissalsPath);
  // Pre-occurrence clients read/write only these three fields and match lineText literally.
  const legacyRows: { file: string; ruleId: string; lineText: string }[] = JSON.parse(fs.readFileSync(stored, 'utf8'));
  assert.notEqual(legacyRows[0].lineText, common);
  fs.writeFileSync(
    stored,
    JSON.stringify(legacyRows.map(({ file, ruleId, lineText }) => ({ file, ruleId, lineText }))),
  );
  assert.deepEqual(
    scan().map(({ anchor }) => anchor.line),
    [9, 6],
  );
  fs.writeFileSync(stored, JSON.stringify([common, distinct].map((lineText) => ({ file, ruleId, lineText }))));
  assert.deepEqual(
    scan().map(({ anchor }) => anchor.line),
    [6, 3],
  );
  await createDismissals(root, options).add({ file: filename, ruleId });
  assert.deepEqual(scan(), []);
});

test('a replacement duplicate group cannot inherit a stale occurrence dismissal', async (context) => {
  const root = tempDirectory(context, 'loadwise-dismiss-replacement-');
  const file = 'images.tsx';
  const ruleId = 'a11y-img-missing-alt';
  for (const sharedContext of [false, true]) {
    const store = createDismissals(root, options);
    function scan(names: string[], header = '') {
      const sections = names.map((name) => [
        'function ' + name + '() {',
        ...(sharedContext ? ['  // same adjacent code'] : []),
        '  return <img src="icon" />;',
        '}',
      ]);
      fs.writeFileSync(path.join(root, file), header + sections.flat().join('\n'));
      const findings = sections.map((section, index) => ({
        file,
        line: header.split('\n').length - 1 + index * section.length + section.length - 1,
        column: 3,
        ruleId,
        message: 'Missing alt',
      }));
      return buildDiagnostics(root, 'loadwise a11y', findings, {
        documentFor: readDiskDocument,
        isDismissed: store.has,
      });
    }
    const [first] = scan(['A', 'B']);
    await store.add(first.anchor.dismissal);
    assert.equal(scan(['A', 'B']).length, 1);
    assert.equal(scan(['A', 'B'], '// unrelated header\n').length, 1);
    assert.equal(scan(['B']).length, 1);
    assert.equal(scan(['B', 'C']).length, 2);
    assert.equal(scan(['C', 'B']).length, 2);
    await store.remove(store.entries());
  }
});

test('a repeated finding keeps its dismissal identity while its buffer has unsaved edits', async (context) => {
  const root = tempDirectory(context, 'loadwise-dismiss-dirty-');
  const filename = path.join(root, 'save.ts');
  const saved = [
    'async function first(items) {',
    '  for (const item of items) {',
    '    await save(item);',
    '  }',
    '}',
    'async function second(items) {',
    '  for (const item of items) {',
    '    await save(item);',
    '  }',
    '}',
    '',
  ].join('\n');
  fs.writeFileSync(filename, saved);
  const store = createDismissals(root, options);
  function scan(text: string, isDirty: boolean) {
    const open = createEditorDocument(filename, text, { version: isDirty ? 2 : 1, isDirty });
    const findings = [3, 8].map((line) => ({
      file: 'save.ts',
      line,
      column: 5,
      ruleId: 'await-in-loop',
      message: 'm',
    }));
    return buildDiagnostics(root, 'loadwise perf', findings, {
      documentFor: () => open,
      savedDocumentFor: (file) => readDiskDocument(file),
      isDismissed: store.has,
    });
  }
  const occurrences = (entries: ReturnType<typeof scan>) => entries.map(({ anchor }) => anchor.dismissal.occurrence);
  const clean = scan(saved, false);
  assert.deepEqual(occurrences(scan(saved + '// note\n', true)), occurrences(clean));

  await store.add(clean[0].anchor.dismissal);
  assert.deepEqual(
    scan(saved + '// note\n', true).map(({ anchor }) => anchor.line),
    [8],
  );
  await store.remove(store.entries());

  const [dismissedWhileDirty] = scan(saved + '// note\n', true);
  await store.add(dismissedWhileDirty.anchor.dismissal);
  assert.deepEqual(
    scan(saved, false).map(({ anchor }) => anchor.line),
    [8],
  );
});

test('Python dismissals distinguish replacement functions with identical neighboring statements', async (context) => {
  const root = tempDirectory(context, 'loadwise-dismiss-python-');
  const file = 'labels.py';
  const store = createDismissals(root, options);
  function scan(firstName: string, header: string[] = []) {
    const source = [firstName, 'second'].flatMap((name) => [
      'def ' + name + '(items):',
      '    # shared context',
      '    result = items.count(1)',
      '    return result',
    ]);
    fs.writeFileSync(path.join(root, file), [...header, ...source].join('\n'));
    const findings = [3, 7].map((line) => ({
      file,
      line: line + header.length,
      column: 5,
      ruleId: 'repeated-count',
      message: 'Repeated count.',
    }));
    return buildDiagnostics(root, 'loadwise perf', findings, { documentFor: readDiskDocument, isDismissed: store.has });
  }
  const [first] = scan('first');
  await store.add(first.anchor.dismissal);
  assert.deepEqual(
    scan('first', ['def unrelated():', '    pass', '']).map(({ anchor }) => anchor.line),
    [10],
  );
  assert.deepEqual(
    scan('replacement').map(({ anchor }) => anchor.line),
    [3, 7],
  );
});

test('separately listed case-variant parent folders are not one spelling', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  try {
    fs.mkdirSync(path.join(root, 'Src'));
    fs.mkdirSync(path.join(root, 'src'));
    fs.writeFileSync(path.join(root, 'Src', 'orders.ts'), 'x');
    fs.symlinkSync(path.join(root, 'Src', 'orders.ts'), path.join(root, 'src', 'orders.ts'), 'file');
  } catch {
    return; // Case-folding filesystem or no symlink rights: the separate folders cannot exist.
  }
  assert.equal(samePathSpelling(path.join(root, 'Src', 'orders.ts'), path.join(root, 'src', 'orders.ts')), false);
});

test('editor quick fix and fix-all reject dirty buffers where the flagged line changed even if an identical line exists nearby', (context) => {
  const root = tempDirectory(context, 'loadwise-stale-dirty-');
  const filename = path.join(root, 'loop.ts');
  const saved = [
    'export async function sync(items: Item[]) {',
    '  for (const item of items) {',
    '    await save(item);',
    '  }',
    '  const item = items[0];',
    '  if (item) {',
    '    await save(item);',
    '  }',
    '}',
  ].join('\n');
  fs.writeFileSync(filename, saved);
  const edited = saved.replace('    await save(item);\n  }\n  const item', '    queue.push(item);\n  }\n  const item');
  const dirty = createEditorDocument(filename, edited, { version: 7, isDirty: true });
  const fix = {
    note: 'Batch save',
    requiresReview: false,
    changes: [
      {
        file: 'loop.ts',
        filename,
        line: 3,
        before: '    await save(item);',
        after: '    pending.push(save(item));',
      },
    ],
  };
  const workspace = {
    rootFor: () => root,
    documentFor: () => dirty,
    snapshotText: () => saved,
    uriFor: (file: string) => file,
    keyOf: (file: string) => file,
    canCreateFiles: true,
    supportsDocumentChanges: true,
    failureHandling: undefined,
  };
  assert.match(String(fixEdit(fix, workspace).error), /changed since the last scan/);
  assert.equal(fixAllEdit([fix], workspace).applied, 0);

  // Inserting lines above the flagged line still maps cleanly to the shifted row.
  const shifted = createEditorDocument(filename, '// header\n' + saved, { version: 8, isDirty: true });
  const shiftedResult = fixEdit(fix, { ...workspace, documentFor: () => shifted });
  assert.equal(shiftedResult.error, undefined);
  assert.ok(shiftedResult.edit);
  const report = [{ file: 'loop.ts', line: 3, column: 5, ruleId: 'batch', message: 'Batch.', fix }];
  const original = createEditorDocument(filename, saved, { version: 1 });
  const published = buildDiagnostics(root, 'loadwise perf', report, { documentFor: () => original });
  const position = { line: 3, character: 4 };
  const actions = codeActions(
    published,
    {
      textDocument: { uri: published[0].uri },
      range: { start: position, end: position },
      context: { diagnostics: [] },
    },
    { ...workspace, documentFor: () => shifted },
    root,
  );
  const action = actions.find(({ title }) => title === 'Apply fix: batch');
  assert.ok(action?.edit);
  assert.deepEqual(action.edit, shiftedResult.edit);

  // A duplicate inserted right before the target plus a separate later edit must be rejected as ambiguous.
  const dupPlusLaterEdit = [
    'export async function sync(items: Item[]) {',
    '  for (const item of items) {',
    '    await save(item);',
    '    await save(item);',
    '  }',
    '  const item = items[0];',
    '  if (item) {',
    '    await save(item); // edited later',
    '  }',
    '}',
  ].join('\n');
  const dupDoc = createEditorDocument(filename, dupPlusLaterEdit, { version: 9, isDirty: true });
  assert.match(String(fixEdit(fix, { ...workspace, documentFor: () => dupDoc }).error), /changed since the last scan/);
});

test('a saved line shift cannot redirect an old editor fix to a different identical call', (context) => {
  const root = tempDirectory(context, 'loadwise-saved-shift-');
  const file = 'orders.ts';
  const filename = path.join(root, file);
  const before = 'one();';
  const saved = [before, 'two();', before].join('\n');
  const shifted = '// header\n// details\n' + saved;
  fs.writeFileSync(filename, saved);
  const finding = (line: number) => ({
    file,
    line,
    column: 1,
    ruleId: 'batch',
    message: 'Batch.',
    fix: { changes: [{ file, line, before, after: 'batch();' }] },
  });
  const report = [finding(3)];
  const closedReport = [finding(3)];
  const closedEntries = buildDiagnostics(root, 'loadwise perf', closedReport, { documentFor: readDiskDocument });
  let document = createEditorDocument(filename, saved, { version: 1 });
  const workspace = { ...diskWorkspace(root), documentFor: () => document };
  const entries = buildDiagnostics(root, 'loadwise perf', report, workspace);
  const { uri } = entries[0];
  const position = { line: 2, character: 1 };
  assert.ok(inlineFix(document, entries, position));
  fs.writeFileSync(filename, shifted);
  document = createEditorDocument(filename, shifted, { version: 2 });
  const republished = buildDiagnostics(root, 'loadwise perf', report, workspace);
  const reopened = buildDiagnostics(root, 'loadwise perf', closedReport, workspace);
  for (const stale of [entries, republished, closedEntries, reopened]) {
    const fix = stale[0].anchor.fix;
    assert.ok(fix);
    assert.match(String(fixEdit(fix, workspace).error), /changed since the last scan/);
    assert.equal(fixAllEdit([fix], workspace).applied, 0);
    assert.deepEqual(codeLenses(stale, uri, document, root), []);
    assert.equal(inlineFix(document, stale, position), undefined);
  }
  document = createEditorDocument(filename, shifted + '\n// typing', { version: 3, isDirty: true });
  const staleFix = entries[0].anchor.fix;
  assert.ok(staleFix);
  assert.equal(fixAllEdit([staleFix], workspace).applied, 0);
  const [fresh] = buildDiagnostics(root, 'loadwise perf', [finding(5)], {
    ...workspace,
    savedDocumentFor: readDiskDocument,
  });
  assert.ok(fresh.anchor.fix);
  assert.ok(fixEdit(fresh.anchor.fix, workspace).edit);
});

test('a multi-file fix checks the saved context of every target before applying any edit', (context) => {
  const root = tempDirectory(context, 'loadwise-saved-target-');
  const primary = path.join(root, 'orders.ts');
  const secondary = path.join(root, 'helpers.ts');
  const saved = 'function orders() {\n  load();\n  save();\n}';
  for (const filename of [primary, secondary]) fs.writeFileSync(filename, saved);
  const change = (file: string, line: number, before: string) => ({ file, line, before, after: before.toUpperCase() });
  const changes = [
    change('orders.ts', 2, '  load();'),
    change('helpers.ts', 2, '  load();'),
    change('helpers.ts', 3, '  save();'),
  ];
  const report = [{ file: 'orders.ts', line: 2, column: 3, ruleId: 'batch', message: 'Batch.', fix: { changes } }];
  let primaryReads = 0;
  let secondaryReads = 0;
  const workspace = {
    ...diskWorkspace(root),
    documentFor: (filename: string) => {
      if (filename === primary) primaryReads++;
      if (filename === secondary) secondaryReads++;
      return readDiskDocument(filename);
    },
  };
  const [entry] = buildDiagnostics(root, 'loadwise perf', report, workspace);
  const fix = entry.anchor.fix;
  assert.ok(fix);
  assert.equal(primaryReads, 1);
  assert.equal(secondaryReads, 1);
  assert.equal(fixAllEdit([fix], workspace).applied, 1);
  assert.equal(primaryReads, 2);
  assert.equal(secondaryReads, 2);

  fs.writeFileSync(secondary, saved.replace('orders', 'invoices'));
  assert.match(String(fixEdit(fix, workspace).error), /changed since the last scan/);
  const stale = fixAllEdit([fix], workspace);
  assert.equal(stale.applied, 0);
  assert.deepEqual(stale.edit.documentChanges, []);

  fs.writeFileSync(secondary, saved);
  const dirty = createEditorDocument(secondary, '// note\n' + saved, { version: 2, isDirty: true });
  const shifted = fixEdit(fix, {
    ...workspace,
    documentFor: (filename) => (filename === secondary ? dirty : readDiskDocument(filename)),
  });
  const target = shifted.edit?.documentChanges?.[1];
  assert.ok(target && 'edits' in target);
  assert.deepEqual(
    target.edits.map((edit) => edit.range.start.line),
    [2, 3],
  );
});

test('a dismissal file saved with a byte order mark is read', (context) => {
  const root = tempDirectory(context, 'loadwise-writes-');
  const stored = path.join(root, dismissalsPath);
  fs.mkdirSync(path.dirname(stored), { recursive: true });
  fs.writeFileSync(stored, '\uFEFF' + JSON.stringify([{ file: 'slow.ts', ruleId: 'r' }]));
  const problems: string[] = [];
  const store = createDismissals(root, { onProblem: (message) => problems.push(message) });
  assert.deepEqual(problems, []);
  assert.equal(store.has({ file: path.join(root, 'slow.ts'), ruleId: 'r' }), true);
});
