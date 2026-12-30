import assert from 'node:assert/strict';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { DiagnosticSeverity } from 'vscode-languageserver';
import { codeLenses } from '../../lib/editor/actions.js';
import { buildDiagnostics } from '../../lib/editor/diagnostics.js';
import { createEditorDocument } from '../../lib/editor/editor-document.js';
import { bulkFixesFor } from '../../lib/editor/fix-edits.js';
import { recommendationRows } from '../../lib/editor/line-recommendations.js';
import { tempProject } from '../shared/temp-project.js';

const file = 'orders.ts';
const before = 'lookup();';
const finding = { file, line: 1, column: 1, ruleId: 'lookup', message: 'Batch the lookup.' };
const changes = [{ file, line: 1, before, after: 'batch();' }];

function project(context: TestContext) {
  const root = tempProject(context, { [file]: before });
  const document = createEditorDocument(path.join(root, file), before, { version: 1 });
  return { root, document, documentFor: () => document };
}

test('contextual notes yield to contract errors, configured rule levels and editor overrides', (context) => {
  const { root, documentFor } = project(context);
  const note = { ...finding, contextualReason: 'The caller may limit the result.' };
  const contract = { ...note, ruleId: 'folder-boundary' };
  const findings = [finding, note, contract, { ...note, level: 'error' }, { ...contract, level: 'warn' }];
  const entries = buildDiagnostics(root, 'loadwise maint', findings, { documentFor, severity: 'default' });
  assert.deepEqual(
    entries.map((entry) => entry.diagnostic.severity),
    [
      DiagnosticSeverity.Warning,
      DiagnosticSeverity.Information,
      DiagnosticSeverity.Error,
      DiagnosticSeverity.Error,
      DiagnosticSeverity.Warning,
    ],
  );
  const overridden = buildDiagnostics(root, 'loadwise maint', findings, { documentFor, severityFor: () => 'hint' });
  assert.deepEqual(
    overridden.map((entry) => entry.diagnostic.severity),
    findings.map(() => DiagnosticSeverity.Hint),
  );
});

test('unsafe edits require review even when the checker omits explicit selection', (context) => {
  const { root, document, documentFor } = project(context);
  for (const requiresReview of [true, undefined]) {
    const entries = buildDiagnostics(
      root,
      'loadwise perf',
      [{ ...finding, fix: { changes, safety: 'unsafe', requiresReview } }],
      { documentFor },
    );
    assert.equal(recommendationRows(document, entries, root, true)[0].status, 'Tab to review');
    assert.equal(recommendationRows(document, entries, root, false)[0].status, 'Review fix');
    assert.equal(codeLenses(entries, entries[0].uri, document, root)[0].command?.title, 'Review fix: lookup');
    assert.deepEqual(bulkFixesFor(entries), { eligible: [], reviewCount: 1 });
  }
});

test('a non-fixable finding never exposes a stale safe edit', (context) => {
  const { root, document, documentFor } = project(context);
  const entries = buildDiagnostics(
    root,
    'loadwise perf',
    [{ ...finding, fixable: false, fix: { changes, safety: 'safe' } }],
    { documentFor },
  );
  assert.equal(entries[0].anchor.fix, undefined);
  assert.equal(recommendationRows(document, entries, root, true)[0].status, 'Manual fix');
  assert.deepEqual(codeLenses(entries, entries[0].uri, document, root), []);
  assert.deepEqual(bulkFixesFor(entries), { eligible: [], reviewCount: 0 });
});
