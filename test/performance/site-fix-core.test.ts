import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';

// Test builders are registered on a loaded builder module before the core reads the builder list.
import testBuilders from '../../lib/performance/site-fixes/database.js';
import { buildFix, createFileCache, loadBuilders } from '../../lib/performance/site-fix.js';
import { dropConflictingComments, rememberCommentRow } from '../../lib/shared/fix/fix-presentation.js';
import { applyFix } from '../../lib/editor/apply-fix.js';
import type { TestContext } from 'node:test';
import type { Finding, FindingFix, SiteFixBuilder, SiteFixInput } from '../../lib/shared/types.js';
import type { FileAccess } from '../../lib/editor/apply-fix.js';
import { findingDetailLines } from '../../lib/shared/reporting/finding-text.js';

const registeredBuilders: Record<string, SiteFixBuilder> = testBuilders;
const received: SiteFixInput[] = [];
registeredBuilders['test-schema-edit'] = (input) => {
  received.push(input);
  const offset = (input.text ?? '').indexOf('}');
  return { edits: [{ start: offset, end: offset, text: '  @@index([userId])\n' }], note: 'Check the index.' };
};
registeredBuilders['test-create-file'] = (input) => {
  received.push(input);
  const { newFile, newText } = input.finding;
  assert.ok(typeof newFile === 'string' && typeof newText === 'string');
  return { targets: [{ file: newFile, create: true, text: newText }] };
};

await loadBuilders();

function tempDir(context: TestContext) {
  const root = tempDirectory(context, 'loadwise-core-');
  return root;
}

test('a finding in a non-JS file gets the raw text and no parsed node', (context) => {
  const schema = path.join(tempDir(context), 'schema.prisma');
  fs.writeFileSync(schema, 'model Post {\n  userId Int\n}\n');
  received.length = 0;
  const fix = buildFix(
    { ruleId: 'test-schema-edit', message: '', file: schema, line: 2, column: 3 },
    createFileCache(),
  );
  assert.equal(received[0]?.node, undefined);
  assert.equal(received[0]?.sourceFile, undefined);
  assert.equal(received[0]?.text, 'model Post {\n  userId Int\n}\n');
  assert.deepEqual(fix, {
    changes: [{ file: schema, line: 3, before: '}', after: '  @@index([userId])\n}' }],
    note: 'Check the index.',
    safety: 'safe',
  });
});

test('a finding without a file can create a new file', (context) => {
  const migration = path.join(tempDir(context), 'migrations', '001_index.sql');
  const finding: Finding = {
    ruleId: 'test-create-file',
    message: '',
    target: 'public.posts',
    newFile: migration,
    newText: 'CREATE INDEX;\n',
  };
  received.length = 0;
  const fix = buildFix(finding, createFileCache());
  assert.equal(received[0]?.text, undefined);
  assert.ok(fix);
  assert.deepEqual(fix.changes, [{ file: migration, line: 1, before: '', after: 'CREATE INDEX;\n', create: true }]);
});

test('a created file is dropped when a different file exists or a JS file does not parse', (context) => {
  const root = tempDir(context);
  const existing = path.join(root, 'taken.sql');
  fs.writeFileSync(existing, 'SELECT 1;\n');
  const build = (newFile: string, newText: string) =>
    buildFix({ ruleId: 'test-create-file', message: '', newFile, newText }, createFileCache());
  assert.equal(build(existing, 'CREATE INDEX;\n'), undefined);
  assert.ok(build(existing, 'SELECT 1;\n'), 'an identical file stays a fix so applying it reports already applied');
  assert.equal(build(path.join(root, 'broken.ts'), 'export class {'), undefined);
  assert.ok(build(path.join(root, 'fine.ts'), 'export class Migration {}\n'));
});

test('applying a created file writes it once and refuses to overwrite other content', () => {
  const files = new Map<string, string>();
  const access: FileAccess = {
    readFile: (file: string) => {
      if (!files.has(file)) throw Object.assign(new Error('missing'), { code: 'ENOENT' });
      return files.get(file);
    },
    writeFile: (file: string, text: string) => {
      files.set(file, text);
    },
  };
  const fix = { changes: [{ file: 'm.sql', line: 1, before: '', after: 'CREATE INDEX;\n', create: true }] };
  assert.deepEqual(applyFix(fix, access), { files: ['m.sql'] });
  assert.equal(files.get('m.sql'), 'CREATE INDEX;\n');
  // A fix whose every file is already applied reports the bare message, so callers can treat it as
  // done.
  assert.equal(applyFix(fix, access).error, 'already applied');
  files.set('m.sql', 'other');
  assert.match(applyFix(fix, access).error ?? '', /already exists with different content/);
  assert.equal(files.get('m.sql'), 'other');
});

test('a fix that creates a file prints the whole file as added lines', () => {
  const change = { file: 'migrations/1_add.sql', line: 1, before: '', after: 'CREATE INDEX a ON t (b);', create: true };
  assert.deepEqual(findingDetailLines({ ruleId: 'test-create-file', message: '', fix: { changes: [change] } }), [
    '  Fix (migrations/1_add.sql, new file):',
    '    + CREATE INDEX a ON t (b);',
  ]);
});

test('multi-target fix records each target comment row against its own file', () => {
  const fileA = 'a.ts';
  const fileB = 'b.ts';
  const multiFix: FindingFix = {
    comment: '// Loadwise test-multi: review both',
    changes: [
      { file: fileA, line: 1, before: 'const a = 1;', after: '// Loadwise test-multi: review both\nconst x = 1;' },
      { file: fileB, line: 2, before: 'const b2 = 2;', after: '// Loadwise test-multi: review both\nconst y2 = 2;' },
    ],
  };
  rememberCommentRow(multiFix, fileA, 0);
  rememberCommentRow(multiFix, fileB, 1);
  const conflictFinding: Finding = {
    ruleId: 'test-other',
    file: fileA,
    message: '',
    fix: {
      changes: [{ file: fileA, line: 1, before: 'const a = 1;', after: 'const z = 1;' }],
    },
  };
  const multiFinding: Finding = { ruleId: 'test-multi', file: fileA, message: '', fix: multiFix };
  dropConflictingComments([conflictFinding, multiFinding]);
  assert.ok(
    !multiFinding.fix?.changes.some((change) => change.after.includes('Loadwise test-multi:')),
    'conflict on the first target file still drops the comment even after recording the second target',
  );

  const secondAnchorFix: FindingFix = {
    comment: '// Loadwise test-multi: review both',
    changes: [
      { file: fileA, line: 1, before: 'const a = 1;', after: '// Loadwise test-multi: review both\nconst x = 1;' },
      { file: fileB, line: 2, before: 'const b2 = 2;', after: '// Loadwise test-multi: review both\nconst y2 = 2;' },
    ],
  };
  rememberCommentRow(secondAnchorFix, fileA, 0);
  rememberCommentRow(secondAnchorFix, fileB, 1);
  const secondAnchorConflict: Finding = {
    ruleId: 'test-other',
    file: fileB,
    message: '',
    fix: {
      changes: [{ file: fileB, line: 2, before: 'const b2 = 2;', after: 'const z2 = 2;' }],
    },
  };
  const secondAnchorFinding: Finding = { ruleId: 'test-multi', file: fileA, message: '', fix: secondAnchorFix };
  dropConflictingComments([secondAnchorConflict, secondAnchorFinding]);
  assert.ok(
    !secondAnchorFinding.fix?.changes.some((change) => change.after.includes('Loadwise test-multi:')),
    'conflict on the second target file drops the comment',
  );

  const nonConflictingFix: FindingFix = {
    comment: '// Loadwise test-multi: review both',
    changes: [
      { file: fileA, line: 1, before: 'const a = 1;', after: '// Loadwise test-multi: review both\nconst x = 1;' },
      { file: fileB, line: 2, before: 'const b2 = 2;', after: '// Loadwise test-multi: review both\nconst y2 = 2;' },
    ],
  };
  rememberCommentRow(nonConflictingFix, fileA, 0);
  rememberCommentRow(nonConflictingFix, fileB, 1);
  const nonConflictingOther: Finding = {
    ruleId: 'test-other',
    file: fileB,
    message: '',
    fix: {
      changes: [{ file: fileB, line: 1, before: 'const b1 = 1;', after: 'const z1 = 1;' }],
    },
  };
  const nonConflictingFinding: Finding = { ruleId: 'test-multi', file: fileA, message: '', fix: nonConflictingFix };
  dropConflictingComments([nonConflictingOther, nonConflictingFinding]);
  assert.ok(
    nonConflictingFinding.fix?.changes.every((change) => change.after.includes('Loadwise test-multi:')),
    'conflict on an unrelated line of the second file leaves the comment intact',
  );
});
