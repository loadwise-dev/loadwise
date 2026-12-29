import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import {
  applyAction,
  buildVisibleRows,
  createInitialTuiState,
  formatFindingForClipboard,
  parseCheckJsonToTuiFindings,
} from '../../lib/shared/tui/state.js';
import { renderFrame } from '../../lib/shared/tui/render.js';

function sampleJson(): string {
  return JSON.stringify({
    performance: {
      findings: [
        {
          ruleId: 'missing-index',
          id: 'perf1',
          level: 'warn',
          file: 'src/db.ts',
          line: 12,
          message: 'Add index on user_id',
        },
        {
          ruleId: 'missing-index',
          id: 'perf2',
          level: 'warn',
          file: 'src/orders.ts',
          line: 44,
          message: 'Add index on user_id',
        },
      ],
    },
    security: {
      findings: [
        {
          ruleId: 'sql-injection',
          id: 'sec1',
          level: 'error',
          file: 'src/api.ts',
          line: 7,
          message: 'Unsafe SQL \x1b]52;c;evil\x07 query',
          fixable: true,
          fix: {
            safety: 'unsafe',
            requiresReview: true,
            changes: [{ file: 'src/api.ts', line: 7, before: 'db.query(raw)', after: 'db.query(safe)' }],
            note: 'Verify parameter order.',
          },
        },
      ],
    },
    _coverage: {
      accessibility: { status: 'not-applicable', reason: 'no-frontend-sources' },
    },
  });
}

test('parseCheckJsonToTuiFindings preserves 100% of findings, coverage, and fix diffs', () => {
  const report = parseCheckJsonToTuiFindings(sampleJson(), process.cwd());
  assert.equal(report.findings.length, 3);
  assert.equal(report.ran, 2);
  assert.equal(report.selected, 2);
  assert.equal(report.coverage.length, 1);
  assert.equal(report.findings[0]?.id, 'sec1');
  assert.equal(report.findings[0]?.fixable, true);
  assert.equal(report.findings[0]?.fixSafety, 'unsafe');
  assert.ok(report.findings[0]?.fixDiff.includes('- db.query(raw)\n+ db.query(safe)'));
});

test('buildVisibleRows groups by rule, file, and flat with filters and expand/collapse', () => {
  const report = parseCheckJsonToTuiFindings(sampleJson(), process.cwd());
  let state = createInitialTuiState(process.cwd(), report);

  // Rule mode groups 3 findings into 2 rule groups, error group first.
  let rows = buildVisibleRows(state);
  assert.equal(rows.length, 2);
  assert.equal(rows[0]?.kind, 'group');
  assert.equal(rows[0]?.label, 'security/sql-injection');

  // Expand first group.
  state = applyAction(state, { type: 'toggle' });
  rows = buildVisibleRows(state);
  assert.equal(rows.length, 3);
  assert.equal(rows[1]?.kind, 'finding');
  assert.equal(rows[1]?.finding.id, 'sec1');

  // Move to finding and toggle detail pane.
  state = applyAction(state, { type: 'move', delta: 1 });
  state = applyAction(state, { type: 'toggle' });
  assert.equal(state.detailOpen, true);

  // Switch to file mode.
  state = applyAction(state, { type: 'cycleMode' });
  assert.equal(state.mode, 'file');
  assert.equal(buildVisibleRows(state).length, 3);

  // Switch to flat mode and filter by query + fixableOnly.
  state = applyAction(state, { type: 'cycleMode' });
  assert.equal(state.mode, 'flat');
  state = applyAction(state, { type: 'toggleFixable' });
  assert.equal(buildVisibleRows(state).length, 1);
  state = applyAction(state, { type: 'setQuery', query: 'does-not-exist' });
  assert.equal(buildVisibleRows(state).length, 0);
});

test('renderFrame sanitizes terminal injection, shows fix diff split pane, and renders unsafe confirm', () => {
  const report = parseCheckJsonToTuiFindings(sampleJson(), process.cwd());
  let state = createInitialTuiState(process.cwd(), report);
  state = applyAction(state, { type: 'toggle' }); // expand security group
  state = applyAction(state, { type: 'move', delta: 1 }); // select sec1
  state = applyAction(state, { type: 'toggle' }); // open detail pane
  state = applyAction(state, { type: 'requestUnsafeConfirm', id: 'sec1' });

  const frame = renderFrame(state, buildVisibleRows(state), 100, 20, false);
  assert.ok(frame.startsWith('\x1b[?2026h\x1b[H'));
  assert.ok(frame.endsWith('\x1b[?2026l'));
  assert.ok(!frame.includes('\x1b]52;c;evil\x07'));
  assert.ok(frame.includes('Suggested fix:'));
  assert.ok(frame.includes('- db.query(raw)'));
  assert.ok(frame.includes('+ db.query(safe)'));
  assert.ok(frame.includes('press y to apply'));
  const inner = frame.slice('\x1b[?2026h\x1b[H'.length, -'\x1b[?2026l'.length);
  const lines = inner.split('\n');
  assert.equal(lines.length, 20);
});

test('renderFrame clearly labels manual-fix findings in the detail pane', () => {
  const report = parseCheckJsonToTuiFindings(sampleJson(), process.cwd());
  let state = createInitialTuiState(process.cwd(), report);
  state = applyAction(state, { type: 'move', delta: 1 }); // performance group
  state = applyAction(state, { type: 'toggle' }); // expand
  state = applyAction(state, { type: 'move', delta: 1 }); // select perf1 (manual)
  state = applyAction(state, { type: 'toggle' }); // open detail pane

  const frame = renderFrame(state, buildVisibleRows(state), 100, 20, false);
  assert.ok(frame.includes('[Manual fix — no automatic fix · y copy · o open in editor]'));
});

test('renderFrame surfaces suggestedRecipe in the detail pane', () => {
  const json = JSON.stringify({
    maintainability: {
      findings: [
        {
          ruleId: 'unused-export',
          id: 'm1',
          level: 'warn',
          file: 'src/types.ts',
          line: 3,
          message: 'Unused type export',
          suggestedRecipe: 'verified-private-types',
        },
      ],
    },
  });
  const report = parseCheckJsonToTuiFindings(json, process.cwd());
  let state = createInitialTuiState(process.cwd(), report);
  state = applyAction(state, { type: 'toggle' });
  state = applyAction(state, { type: 'move', delta: 1 });
  state = applyAction(state, { type: 'toggle' });

  const frame = renderFrame(state, buildVisibleRows(state), 110, 20, false);
  assert.ok(frame.includes('[Recipe: npx loadwise fix --all --recipe verified-private-types'));
});

test('parseCheckJsonToTuiFindings resolves both projectDir-relative and cwd-relative paths', () => {
  const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-tui-paths-'));
  try {
    const projectDir = path.join(tmpRoot, 'proj');
    fs.mkdirSync(path.join(projectDir, 'src'), { recursive: true });
    const target = path.join(projectDir, 'src', 'a.ts');
    fs.writeFileSync(target, 'export const a = 1;\n');
    const relFromCwd = path.relative(process.cwd(), target).replaceAll('\\', '/');

    const json = JSON.stringify({
      maintainability: {
        findings: [
          { ruleId: 'r1', id: 'id1', level: 'warn', file: 'src/a.ts', line: 1, message: 'Relative to project' },
        ],
      },
      performance: {
        findings: [{ ruleId: 'r2', id: 'id2', level: 'warn', file: relFromCwd, line: 1, message: 'Relative to cwd' }],
      },
    });
    const report = parseCheckJsonToTuiFindings(json, projectDir);
    assert.equal(report.findings.length, 2);
    for (const f of report.findings) {
      assert.equal(f.absPath, target);
      assert.ok(fs.existsSync(f.absPath));
    }
  } finally {
    fs.rmSync(tmpRoot, { recursive: true, force: true });
  }
});

test('renderFrame wraps long finding messages across multiple lines in the detail pane', () => {
  const longMessage =
    'No scanned file imports this export anywhere in the workspace. Check external callers, dynamic requires, and public package entry points before removing it.';
  const json = JSON.stringify({
    maintainability: {
      findings: [{ ruleId: 'unused-export', id: 'w1', level: 'warn', file: 'src/a.ts', line: 1, message: longMessage }],
    },
  });
  const report = parseCheckJsonToTuiFindings(json, process.cwd());
  let state = createInitialTuiState(process.cwd(), report);
  state = applyAction(state, { type: 'toggle' });
  state = applyAction(state, { type: 'move', delta: 1 });
  state = applyAction(state, { type: 'toggle' });

  const frame = renderFrame(state, buildVisibleRows(state), 60, 20, false);
  assert.ok(frame.includes('public package entry points'));
});

test('new navigation, filter reset, group toggle, and detail scroll actions work cleanly', () => {
  const report = parseCheckJsonToTuiFindings(sampleJson(), process.cwd());
  let state = createInitialTuiState(process.cwd(), report);
  assert.equal(state.counts.fixable, 1);
  assert.equal(state.counts.recipe, 0);

  // Expand all groups and jump directly to findings.
  state = applyAction(state, { type: 'toggleAllGroups' });
  assert.equal(buildVisibleRows(state).length, 5);
  state = applyAction(state, { type: 'jumpFinding', delta: 1 });
  assert.equal(buildVisibleRows(state)[state.cursor]?.kind, 'finding');
  state = applyAction(state, { type: 'expandOrDetail' });
  assert.equal(state.detailOpen, true);

  // Scroll detail and ensure cursor movement resets detailScroll.
  state = applyAction(state, { type: 'scrollDetail', delta: 5 });
  assert.equal(state.detailScroll, 5);
  state = applyAction(state, { type: 'collapseOrParent' });
  assert.equal(buildVisibleRows(state)[state.cursor]?.kind, 'group');
  assert.equal(state.detailScroll, 0);

  // Direct view switch and filter reset.
  state = applyAction(state, { type: 'setMode', mode: 'file' });
  assert.equal(state.mode, 'file');
  state = applyAction(state, { type: 'setQuery', query: 'orders' });
  state = applyAction(state, { type: 'toggleFixable' });
  state = applyAction(state, { type: 'resetFilters' });
  assert.equal(state.query, '');
  assert.equal(state.fixableOnly, false);

  // Mark fixed updates fixable and fixed counts.
  state = applyAction(state, { type: 'markFixed', id: 'sec1' });
  assert.equal(state.counts.fixed, 1);
  assert.equal(state.counts.fixable, 0);
});

test('renderFrame displays source context, recipe badge, and sub-bar counts, and clipboard formatter includes details', () => {
  const json = JSON.stringify({
    maintainability: {
      findings: [
        {
          ruleId: 'unused-export',
          id: 'r1',
          level: 'warn',
          file: 'src/types.ts',
          line: 3,
          message: 'Unused type export',
          suggestedRecipe: 'verified-private-types',
        },
      ],
    },
  });
  const report = parseCheckJsonToTuiFindings(json, process.cwd());
  let state = createInitialTuiState(process.cwd(), report);
  state = applyAction(state, { type: 'toggle' });
  state = applyAction(state, { type: 'move', delta: 1 });
  state = applyAction(state, { type: 'toggle' });

  const snippet = ['  2 │ const x = 1;', '▶ 3 │ export type Foo = string;', '  4 │ const y: Foo = "a";'];
  const frame = renderFrame(state, buildVisibleRows(state), 110, 22, false, () => snippet);
  assert.ok(frame.includes('0 fixable · 1 recipe · 0 manual'));
  assert.ok(frame.includes('[recipe]'));
  assert.ok(frame.includes('Source context:'));
  assert.ok(frame.includes('▶ 3 │ export type Foo = string;'));

  const copied = formatFindingForClipboard(report.findings[0], snippet);
  assert.ok(copied.includes('maintainability/unused-export'));
  assert.ok(copied.includes('npx loadwise fix --all --recipe verified-private-types'));
  assert.ok(copied.includes('▶ 3 │ export type Foo = string;'));
});
