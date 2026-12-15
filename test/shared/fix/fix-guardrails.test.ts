import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { applyBulkFixes } from '../../../lib/shared/fix.js';
import { coalesceImportChanges } from '../../../lib/shared/fix/fix-imports.js';
import { applyFixSafely } from '../../../lib/shared/fix/fix-safety.js';
import { hunksFor, lineStartsOf } from '../../../lib/shared/fix/fix-hunks.js';
import { changeKey } from '../../../lib/shared/fix/fix-staging.js';
import { introducedTypeErrors } from '../../../lib/shared/fix/fix-typecheck.js';
import { projectFileAccess } from '../../../lib/shared/fix/project-file-access.js';
import { formatSarif } from '../../../lib/shared/formats/sarif.js';
import { printResult } from '../../../lib/shared/reporting/source-report.js';
import { fileKey } from '../../../lib/shared/system/file-key.js';
import { realTarget } from '../../../lib/shared/system/real-target.js';
import type { Finding } from '../../../lib/shared/types.js';
import { tempProject } from '../temp-project.js';

test('BOM preservation follows a file through a folder alias or a different Windows spelling', (context) => {
  const root = tempProject(context, { 'src/Marked.ts': '\uFEFFconst value = 1;' });
  fs.symlinkSync(path.join(root, 'src'), path.join(root, 'alias'), 'junction');
  const files = projectFileAccess([root]);
  const before = files.readFile('src/Marked.ts');
  const file = process.platform === 'win32' ? 'alias/marked.ts' : 'alias/Marked.ts';
  files.writeFiles([{ file, before, after: 'const value = 2;' }]);
  assert.equal(fs.readFileSync(path.join(root, 'src/Marked.ts'), 'utf8'), '\uFEFFconst value = 2;');
});

test('import merging uses canonical file keys but retains the original spelling', () => {
  const otherSpelling = process.platform === 'win32' ? 'app.ts' : './App.ts';
  const changes = coalesceImportChanges(
    [
      { file: 'App.ts', line: 1, before: '', after: "import { first } from 'pkg';" },
      { file: otherSpelling, line: 1, before: '', after: "import { second } from 'pkg';" },
    ],
    () => "import { existing } from 'pkg';",
  );
  assert.equal(changes.length, 1);
  assert.equal(changes[0].file, 'App.ts');
  assert.equal(changes[0].after, "import { existing, first, second } from 'pkg';");
});

test('the binding gate permits existing errors but refuses new ones even when another error remains', (context) => {
  const file = 'source.ts';
  const before = 'const value = 1;';
  const duplicate = 'function read() {}';
  const text = [before, 'const value = 2;', duplicate, duplicate, 'run();'].join('\n');
  const root = tempProject(context, { [file]: text });
  const preview = (after: string) =>
    applyBulkFixes(
      [
        {
          file,
          line: 5,
          ruleId: 'fixture',
          message: 'Test finding.',
          fix: { changes: [{ file, line: 5, before: 'run();', after }] },
        },
      ],
      root,
      { verifyTypes: false, dryRun: true },
    );
  assert.equal(preview('runSafely();').applied.length, 1);
  assert.match(preview('const value = 3;').refused[0].reason, /redeclare/);
  assert.match(preview(duplicate).refused[0].reason, /duplicate implementation of read/);
});

test('explicit selection stays out of SARIF replacements and both forms of Fix all', async (context) => {
  const file = 'source.ts';
  const lines = ['first();', 'second();', 'third();'];
  const root = tempProject(context, { [file]: lines.join('\n') });
  const findings: Finding[] = lines.map((before, index) => ({
    ruleId: 'fixture',
    file,
    line: index + 1,
    column: 1,
    message: 'Test finding.',
    impactLevel: 'medium',
    fix: {
      requiresExplicitSelection: index === 0,
      changes: [{ file, line: index + 1, before, after: 'replaced();' }],
    },
  }));
  const [run] = JSON.parse(formatSarif([{ pillar: 'security', root, report: { findings } }])).runs;
  assert.equal(run.results[0].fixes, undefined);
  assert.equal(run.results[1].fixes.length, 1);
  const changed = new Map<string, [number, number][]>([[fileKey(file), [[1, 3]]]]);
  for (const changedLines of [undefined, changed]) {
    const output: string[] = [];
    await printResult(
      { scannedFiles: 1, findings },
      { projectDirectory: root, ignore: [], changedLines, fixCommand: 'demo' },
      { command: 'sec', contractRules: new Set() },
      (line) => output.push(line),
    );
    const automatic = findings
      .slice(1)
      .map(({ id }) => id)
      .join(',');
    assert.deepEqual(
      output.filter((line) => line.startsWith('Fix all:')),
      [`Fix all: demo ${changedLines ? '--id' : '--fix --only'} ${automatic}`],
    );
  }
});

test('a dangling relative link is resolved from its physical parent even with trailing separators', (context) => {
  const directory = tempProject(context, { 'inside/alias-parent/file': '', 'outside/target/file': '' });
  const root = path.join(directory, 'inside');
  const physical = path.join(directory, 'outside', 'target');
  const alias = path.join(root, 'alias-parent', 'linked');
  fs.symlinkSync(physical, alias, process.platform === 'win32' ? 'junction' : 'dir');
  const expected = path.join(directory, 'outside', 'missing');
  const relative = path.join('..', 'missing');
  const destination = path.join(physical, 'relative');
  if (process.platform === 'win32') {
    // Junctions need no symlink privilege, but readlink always returns an absolute path for them.
    fs.symlinkSync(expected, destination, 'junction');
    context.mock.method(fs, 'readlinkSync', () => relative);
  } else fs.symlinkSync(relative, destination, 'dir');
  const linked = path.join(alias, 'relative');
  assert.equal(realTarget(linked), expected);
  assert.equal(realTarget(linked + path.sep), expected);
  assert.throws(() => projectFileAccess([root]).assertCanFix(path.join(linked, 'new.ts')), /outside project root/);
});

test('the syntax gate stages successive writes to a file against its first preimage', (context) => {
  const root = tempProject(context, { 'file.ts': 'const value = 1;' });
  const files = projectFileAccess([root]);
  const result = applyFixSafely(
    (file, staged) => {
      const before = staged.readFile(file);
      staged.writeFile(file, before.replace('1;', ''));
      staged.writeFile(file, staged.readFile(file) + '2;');
      return { error: undefined };
    },
    'file.ts',
    files,
  );
  assert.equal(result.error, undefined);
  assert.equal(files.readFile('file.ts'), 'const value = 2;');
});

test('a hunk that consumes a line break includes the joined row and matches its normalized key', () => {
  const file = path.resolve('file.ts');
  for (const ending of ['\n', '\r\n']) {
    const text = 'one' + ending + 'two' + ending + 'three';
    const [change] = hunksFor(
      { filename: file, text, lineStarts: lineStartsOf(text) },
      [{ start: 3, end: 3 + ending.length, text: '' }],
      0,
    );
    assert.equal(change.before, 'one' + ending + 'two');
    assert.equal(change.after, 'onetwo');
    assert.equal(changeKey(file, change), changeKey(file, { ...change, before: 'one\ntwo' }));
  }
});

test('an explicit automatic fix cannot consume an unselected review edit', (context) => {
  const root = tempProject(context, { 'file.ts': 'let value = 1;' });
  const change = { file: 'file.ts', line: 1, before: 'let value = 1;', after: 'const value = 1;' };
  const selected = { id: 'auto', message: 'automatic', ruleId: 'prefer-const', fix: { changes: [change] } };
  const other = { ...selected, id: 'review', fix: { changes: [change], requiresReview: true } };
  assert.throws(
    () =>
      applyBulkFixes([selected], root, {
        reviewReservations: [selected, other],
        selectedById: true,
        includeReview: true,
        requireAll: true,
      }),
    /individual approval/,
  );
  assert.equal(fs.readFileSync(path.join(root, 'file.ts'), 'utf8'), change.before);
});

test('standalone fixes reject new duplicate bindings before writing', (context) => {
  const original = 'const value = 1;';
  const root = tempProject(context, { 'file.ts': original });
  const files = projectFileAccess([root]);
  const result = applyFixSafely(
    (file, staged) => {
      staged.writeFile(file, staged.readFile(file) + 'const value = 2;');
      return { error: undefined };
    },
    'file.ts',
    files,
  );
  assert.match(result.error ?? '', /binding conflict/);
  assert.equal(files.readFile('file.ts'), original);
});

test('the semantic gate catches missing properties and ignores pre-existing errors', (context) => {
  const before = 'export const value: { name: string } = { name: "safe" };';
  const root = tempProject(context, {
    'tsconfig.json': '{"compilerOptions":{"types":[],"noLib":true}}',
    'app.ts': before,
  });
  const app = path.join(root, 'app.ts');
  const invalid = before.replace('{ name: "safe" }', '{}');
  const updates = new Map([[app, invalid]]);
  assert.match(introducedTypeErrors(root, new Map([[app, before]]), updates).get(app) ?? '', /TS2741/);
  assert.deepEqual([...introducedTypeErrors(root, new Map([[app, invalid]]), updates)], []);
});

test('the type gate resolves imports inside newly created virtual directories', (context) => {
  const compilerOptions = { types: [], noLib: true, paths: { '@generated/*': ['${configDir}/generated/*'] } };
  const before = 'export const value = 1;';
  const root = tempProject(context, { 'tsconfig.json': JSON.stringify({ compilerOptions }), 'app.ts': before });
  const app = path.join(root, 'app.ts');
  const helper = path.join(root, 'generated', 'nested', 'helper.ts');
  const originals = new Map([
    [app, before],
    [helper, undefined],
  ]);
  const updates = new Map([
    [app, "import { value } from '@generated/nested/helper'; export const result: number = value;"],
    [helper, before],
  ]);
  assert.deepEqual([...introducedTypeErrors(root, originals, updates)], []);
  updates.set(helper, "export const value = 'wrong';");
  assert.match(introducedTypeErrors(root, originals, updates).get(app) ?? '', /TS2322/);
  assert.equal(fs.existsSync(path.dirname(helper)), false);
});
