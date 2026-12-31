import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { pathToFileURL } from 'node:url';
import { buildDiagnostics, findingFixIsApplied, hoverFor } from '../../lib/editor/diagnostics.js';
import { inlayHints, recommendationRows } from '../../lib/editor/line-recommendations.js';
import { codeLenses } from '../../lib/editor/actions.js';
import { createDismissals } from '../../lib/editor/dismissals.js';
import { createEditorDocument } from '../../lib/editor/editor-document.js';
import { hoverMarkdown } from '../../lib/editor/hover-markdown.js';
import { fixEdit } from '../../lib/editor/fix-edits.js';
import { tempDirectory, tempProject } from '../shared/temp-project.js';

test('a manual finding on the same line cannot replace the advertised Tab fix', (context) => {
  const file = 'orders.ts';
  const before = 'lookup();';
  const after = 'batch();';
  const root = tempProject(context, { [file]: before });
  const document = createEditorDocument(path.join(root, file), before, { version: 1 });
  const location = { file, line: 1, column: 1 };
  const entries = buildDiagnostics(
    root,
    'loadwise perf',
    [
      { ...location, ruleId: 'manual', message: 'Inspect the query.' },
      {
        ...location,
        ruleId: 'batch',
        message: 'Batch the lookup.',
        fix: { changes: [{ file, line: 1, before, after }] },
      },
    ],
    { documentFor: () => document },
  );
  const [row] = recommendationRows(document, entries, root, true);
  assert.equal(row.replacement, after);
  assert.equal(row.otherFindings, 1);
  const visible = { start: { line: 0, character: 0 }, end: { line: 1, character: 0 } };
  const [hint] = inlayHints(document, entries, visible, root, true);
  assert.equal(hint.label, 'Tab to fix · batch(); +1');
});

test('a project recipe is visible without promising a one-line fix', (context) => {
  const file = 'types.ts';
  const source = 'export type SubmissionSummary = string;';
  const root = tempProject(context, { [file]: source });
  const document = createEditorDocument(path.join(root, file), source, { version: 1 });
  const finding = {
    file,
    line: 1,
    column: 13,
    ruleId: 'unused-export',
    message: 'No scanned file imports this type.',
    suggestedRecipe: 'verified-private-types',
    fixable: false,
  };
  const options = { documentFor: () => document };
  const entries = buildDiagnostics(root, 'loadwise maint', [finding], options);
  const preview = 'npx loadwise fix --all --recipe verified-private-types --dry-run';
  const visible = { start: { line: 0, character: 0 }, end: { line: 1, character: 0 } };
  for (const tab of [true, false]) {
    const [row] = recommendationRows(document, entries, root, tab);
    assert.equal(row.status, 'Recipe');
    assert.equal(row.replacement, '');
    assert.ok(row.steps.join(' ').includes(preview));
    const [hint] = inlayHints(document, entries, visible, root, tab);
    assert.match(String(hint.label), /^Recipe ·/);
  }
  const hover = hoverFor(document, entries, { line: 0, character: 13 }, root)?.markdown;
  assert.ok(hover);
  assert.ok(hover.includes(preview));
  assert.doesNotMatch(hover, /Manual fix|Tab to fix/);
  const unknown = buildDiagnostics(root, 'loadwise maint', [{ ...finding, suggestedRecipe: './local.cjs' }], options);
  assert.equal(recommendationRows(document, unknown, root, true)[0].status, 'Manual fix');
});

test('distinct findings with identical hover text count separately but share a tooltip section', (context) => {
  const file = 'orders.ts';
  const source = 'lookup(); lookup();';
  const root = tempProject(context, { [file]: source });
  const document = createEditorDocument(path.join(root, file), source, { version: 1 });
  const findings = [1, 11].map((column) => ({
    file,
    line: 1,
    column,
    ruleId: 'manual',
    message: 'Inspect the query.',
  }));
  const entries = buildDiagnostics(root, 'loadwise perf', findings, { documentFor: () => document });
  const [row] = recommendationRows(document, entries, root, false);
  assert.equal(row.otherFindings, 1);
  assert.deepEqual(row.ruleIds, ['manual']);
  const visible = { start: { line: 0, character: 0 }, end: { line: 1, character: 0 } };
  const [hint] = inlayHints(document, entries, visible, root);
  assert.match(String(hint.label), /\+1$/);
  assert.deepEqual(hint.tooltip, inlayHints(document, entries.slice(0, 1), visible, root)[0].tooltip);
});

test('a mixed-ending buffer hides only the exact edit and drops the stale bulk lens', (context) => {
  const file = 'orders.ts';
  const source = 'first();\r\nsecond();\nthird();';
  const root = tempProject(context, { [file]: source });
  const filename = path.join(root, file);
  const saved = createEditorDocument(filename, source, { version: 1 });
  const findings = ['first();', 'second();'].map((before, index) => ({
    file,
    line: index + 1,
    column: 1,
    ruleId: 'batch',
    message: 'Batch this call.',
    fix: { changes: [{ file, line: index + 1, before, after: before.toUpperCase() }] },
  }));
  const entries = buildDiagnostics(root, 'loadwise perf', findings, { documentFor: () => saved });
  const edited = source.replace('first', 'FIRST');
  const dirty = (text: string) => createEditorDocument(filename, text, { version: 2, isDirty: true });
  assert.ok(findingFixIsApplied(entries[0], dirty(edited)));
  assert.equal(findingFixIsApplied(entries[0], dirty(edited.replace('third', 'other'))), false);
  const secondEdit = source.replace('second', 'SECOND');
  assert.ok(findingFixIsApplied(entries[1], dirty(secondEdit)));
  assert.equal(findingFixIsApplied(entries[1], dirty(secondEdit.replace('first', 'other'))), false);
  assert.equal(findingFixIsApplied(entries[1], dirty(secondEdit.replace('\r\n', '\n'))), false);
  const lenses = codeLenses(entries, entries[0].uri, dirty(edited), root);
  assert.deepEqual(
    lenses.map(({ command }) => command?.title),
    ['Apply fix: batch', 'Dismiss'],
  );
});

test('hover line-ending and indentation normalization does not announce a wrapped preview', () => {
  const anchor = { ruleId: 'batch', message: 'Batch.', suggestion: undefined };
  const markdown = hoverMarkdown('typescript', anchor, undefined, {
    example: undefined,
    comparison: { kind: 'source', before: '\tfirst();\r\n\tsecond();', after: '\tbatch();' },
  });
  assert.ok(markdown);
  assert.doesNotMatch(markdown, /Code wraps for display/);
});

test('a wrapped hover shows every replacement line and preserves the exact edit', (context) => {
  const root = tempDirectory(context, 'loadwise-hover-');
  const file = 'orders.ts';
  const filename = path.join(root, file);
  const uri = pathToFileURL(filename).href;
  const before = 'load(' + 'x'.repeat(420) + ');';
  const after = Array.from({ length: 20 }, (_, row) => 'loadOnce(' + 'y'.repeat(420) + row + ');').join('\n');
  fs.writeFileSync(filename, before);
  const document = createEditorDocument(filename, before, { version: 1 });
  const [entry] = buildDiagnostics(
    root,
    'loadwise perf',
    [
      {
        file,
        line: 1,
        column: 1,
        ruleId: 'array-repeated-membership',
        message: 'Repeated work. A follow-up sentence belongs in hover, including [literal formatting].',
        fix: {
          changes: [{ file, line: 1, before, after }],
          note: 'Keep the original result and review the following call sites.',
          requiresReview: true,
        },
      },
    ],
    { documentFor: () => document },
  );
  assert.equal(entry.diagnostic.message, 'Repeated work.');
  const markdown = hoverFor(document, [entry], { line: 0, character: 1 }, root)?.markdown;
  assert.ok(markdown);
  assert.match(markdown, /\*\*Why this was flagged\*\*/);
  assert.match(markdown, /sentence belongs in hover/);
  assert.ok(markdown.includes('\\[literal formatting\\]'));
  assert.match(markdown, /\*\*What to change\*\*/);
  assert.match(markdown, /\*\*Suggested replacement\*\*/);
  assert.match(markdown, /Code wraps for display/);
  assert.match(markdown, /Keep the original result/);
  assert.match(markdown, /Review this change and apply it individually/);
  assert.match(markdown, /Use the Apply fix code action/);
  const blocks = [...markdown.matchAll(/```typescript\n([\s\S]*?)\n```/g)].map((match) => match[1].split('\n'));
  assert.equal(blocks.length, 2);
  for (const block of blocks) {
    assert.ok(
      block.every((line) => line.length <= 80),
      'even unbroken code is kept within the preview width',
    );
  }
  assert.equal(blocks[0].join(''), before);
  assert.equal(blocks[1].join(''), after.replaceAll('\n', ''));
  assert.ok(blocks[1].length > 20);
  assert.ok(entry.anchor.fix);
  const result = fixEdit(entry.anchor.fix, {
    rootFor: () => root,
    documentFor: () => document,
    uriFor: () => uri,
    keyOf: (target) => target,
    supportsDocumentChanges: false,
    canCreateFiles: false,
    failureHandling: undefined,
  });
  assert.ok(result.edit, result.error);
  assert.equal(result.edit.changes?.[uri][0].newText, after);
});

test('a report suggestion stays visible when a refreshed hover has no usable comparison', (context) => {
  const root = tempDirectory(context, 'loadwise-hover-');
  const file = 'orders.ts';
  const filename = path.join(root, file);
  const code = 'lookup();';
  fs.writeFileSync(filename, code);
  const saved = createEditorDocument(filename, code, { version: 1 });
  const entries = buildDiagnostics(
    root,
    'loadwise perf',
    [
      {
        file,
        line: 1,
        column: 1,
        ruleId: 'manual-review-only',
        message: 'This lookup depends on the caller. Inspect its contract first.',
        suggestion: 'Batch the lookup only after confirming that caller order is stable.',
      },
    ],
    { documentFor: () => saved },
  );
  const dirty = createEditorDocument(filename, code + '\n// Work in progress', { version: 2, isDirty: true });
  const markdown = hoverFor(dirty, entries, { line: 0, character: 1 }, root)?.markdown;
  assert.ok(markdown);
  assert.match(markdown, /\*\*What to change\*\*/);
  assert.match(markdown, /Batch the lookup only after confirming that caller order is stable/);
  assert.match(markdown, /_Manual fix — no one-click autofix is available for this finding\._/);
  assert.doesNotMatch(markdown, /(?:Suggested|Illustrative) replacement|Apply fix/);
});

test('a long index recommendation is sent in full at the end of the flagged line', (context) => {
  const root = tempDirectory(context, 'loadwise-index-hover-');
  const file = 'orders.ts';
  const filename = path.join(root, file);
  const before = '  status: string;';
  const editedLine = "@Entity('orders')";
  const after = "  @Index('school_admin_invitations_status_email_expiration_idx', ['status', 'email', 'expiresAt'])";
  const text = before + '\n' + editedLine;
  fs.writeFileSync(filename, text);
  const document = createEditorDocument(filename, text, { version: 1 });
  const entries = buildDiagnostics(
    root,
    'loadwise perf',
    [
      {
        file,
        line: 1,
        column: 3,
        ruleId: 'index-missing-filter',
        message: 'Add an index for this filter.',
        suggestion: after.trim(),
        fix: { changes: [{ file, line: 2, before: editedLine, after: after.trim() + '\n' + editedLine }] },
      },
    ],
    { documentFor: () => document },
  );
  const [hint] = inlayHints(
    document,
    entries,
    {
      start: { line: 0, character: 0 },
      end: { line: 0, character: before.length },
    },
    root,
  );
  assert.equal(hint.label, 'Quick Fix · ' + after.trim());
  assert.equal(hint.textEdits, undefined);
  assert.deepEqual(hint.position, { line: 0, character: before.length });
  assert.ok(hint.tooltip && typeof hint.tooltip === 'object');
  const block = hint.tooltip.value.split('**Suggested replacement**')[1].match(/```typescript\n([\s\S]*?)\n```/);
  assert.equal(block?.[1].replaceAll('\n', ''), after.trim() + editedLine);
});

test('hover preview keeps whitespace-only fix blocks instead of collapsing lines to empty strings', (context) => {
  const file = 'blank.ts';
  const before = '   \n\t';
  const after = '  \n   ';
  const root = tempProject(context, { [file]: before });
  const document = createEditorDocument(path.join(root, file), before, { version: 1 });
  const [entry] = buildDiagnostics(
    root,
    'loadwise maint',
    [
      {
        file,
        line: 1,
        column: 1,
        ruleId: 'whitespace-test',
        message: 'Normalize blank lines.',
        fix: { changes: [{ file, line: 1, before, after }] },
      },
    ],
    { documentFor: () => document },
  );
  const markdown = hoverFor(document, [entry], { line: 0, character: 0 }, root)?.markdown;
  assert.ok(markdown);
  const blocks = [...markdown.matchAll(/```typescript\n([\s\S]*?)\n```/g)].map((match) => match[1]);
  assert.deepEqual(blocks, [before.replaceAll('\t', '    '), after]);
});

test('dismissals.add refuses the workspace root path so dismissed.json stays valid', async (context) => {
  const root = tempProject(context, { 'a.ts': 'const a = 1;\n' });
  const problems: string[] = [];
  const store = createDismissals(root, { onProblem: (message) => problems.push(message) });
  await store.add({ file: root, ruleId: 'test-rule', lineText: 'const a = 1;' });
  assert.equal(store.entries().length, 0);
  store.reload();
  assert.deepEqual(problems, []);
});
