import assert from 'node:assert/strict';
import test from 'node:test';
import { dropConflictingComments, rememberCommentRow } from '../../lib/shared/fix/fix-presentation.js';
import { applyFix } from '../../lib/editor/apply-fix.js';
import type { Finding, FindingFix } from '../../lib/shared/types.js';
import type { FileAccess } from '../../lib/editor/apply-fix.js';
import { findingDetailLines } from '../../lib/shared/reporting/finding-text.js';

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
