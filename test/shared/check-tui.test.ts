import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { stripVTControlCharacters } from 'node:util';
import {
  applyAction,
  buildVisibleRows,
  createInitialTuiState,
  formatFindingForClipboard,
  parseCheckJsonToTuiFindings,
} from '../../lib/shared/tui/state.js';
import { canRenderFrame, layoutHeights, renderFrame } from '../../lib/shared/tui/render.js';
import { cellWidth, fit, wrapLine } from '../../lib/shared/tui/text.js';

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
  const fileRows = buildVisibleRows(state);
  assert.equal(fileRows.length, 4);
  const selected = fileRows[state.cursor];
  assert.ok(selected?.kind === 'finding' && selected.finding.id === 'sec1');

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

  const frame = renderFrame(state, buildVisibleRows(state), { cols: 100, termRows: 20, color: false });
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

  const frame = renderFrame(state, buildVisibleRows(state), { cols: 100, termRows: 20, color: false });
  assert.ok(frame.includes('Manual fix · no automatic fix'));
  assert.match(frame, /o open +y copy/);
  assert.doesNotMatch(frame, /f fix/);
});

function singleFindingJson(pillar: string, finding: Record<string, unknown>): string {
  return JSON.stringify({ [pillar]: { findings: [finding] } });
}

test('TUI bulk eligibility needs an explicit safe change and excludes review-only fixes', () => {
  const changes = [{ file: 'foo.ts', line: 1, before: 'foo', after: 'bar' }];
  const fixes = [
    undefined,
    { changes },
    { changes, safety: 'safe', requiresReview: true },
    { changes, safety: 'safe', requiresExplicitSelection: true },
    { changes, safety: 'safe' },
  ];
  const findings = fixes.map((fix, index) => ({ ruleId: 'rule', id: index, fixable: true, fix }));
  const report = parseCheckJsonToTuiFindings(JSON.stringify({ performance: { findings } }), process.cwd());
  assert.deepEqual(
    report.findings.map((finding) => finding.fixSafety),
    ['none', 'unsafe', 'unsafe', 'unsafe', 'safe'],
  );
});

test('invalid rescans are rejected and incomplete coverage never claims a clean scan', () => {
  for (const invalid of ['[]', '{}', '{"performance":{}}', '{"performance":{"findings":[false]}}']) {
    assert.throws(() => parseCheckJsonToTuiFindings(invalid, process.cwd()));
  }
  const report = {
    performance: { findings: [] },
    reliability: null,
    _coverage: { reliability: { status: 'incomplete', exitCode: 2 } },
  };
  const parsed = parseCheckJsonToTuiFindings(JSON.stringify(report), process.cwd());
  const state = createInitialTuiState(process.cwd(), parsed);
  const frame = renderFrame(state, [], { cols: 80, termRows: 12 });
  assert.match(frame, /reliability incomplete/);
  assert.doesNotMatch(frame, /project is clean/);
  const clean = parseCheckJsonToTuiFindings('{"performance":{"findings":[]}}', process.cwd());
  assert.match(renderFrame(createInitialTuiState('.', clean), [], { cols: 80, termRows: 12 }), /project is clean/);
});

test('skipped files keep empty TUI reports from claiming a clean scan', () => {
  function report(skippedFiles: unknown, _coverage?: unknown) {
    const json = JSON.stringify({ performance: { findings: [], skippedFiles }, _coverage });
    return parseCheckJsonToTuiFindings(json, process.cwd());
  }
  for (const skippedFiles of [2, [{ file: 'broken.ts', reason: 'parse' }]]) {
    const parsed = report(skippedFiles);
    const frame = renderFrame(createInitialTuiState('.', parsed), [], { cols: 80, termRows: 12 });
    assert.match(frame, /performance skipped [12] file/);
    assert.doesNotMatch(frame, /project is clean/);
  }
  assert.deepEqual(report(1, { performance: { status: 'incomplete', exitCode: 2 } }).coverage, [
    'performance incomplete (exit 2)',
  ]);
  for (const skippedFiles of [0, []]) assert.deepEqual(report(skippedFiles).coverage, []);
  for (const invalid of [-1, '0', {}]) assert.throws(() => report(invalid), /Invalid performance/);
  for (const malformed of [null, [], { performance: false }]) {
    assert.throws(() => report(0, malformed), /coverage/);
  }
});

test('TUI search accepts displayed #IDs, shows action results, and marks only the chosen checker', () => {
  const findings = [
    { ruleId: 'rule', id: 'a123' },
    { ruleId: 'other', id: 'b456' },
  ];
  const report = parseCheckJsonToTuiFindings(
    JSON.stringify({ performance: { findings }, reliability: { findings } }),
    process.cwd(),
  );
  let state = createInitialTuiState(process.cwd(), report);
  state = applyAction(state, { type: 'setQuery', query: '#a123' });
  assert.equal(buildVisibleRows(state).length, 2);
  state = applyAction(state, { type: 'markFixed', checkerShort: 'perf', ids: new Set(['a123', 'b456']) });
  assert.equal(state.counts.fixed, 2);
  assert.ok(state.findings.every((finding) => finding.fixed === (finding.pillar === 'performance')));
  state = applyAction(state, { type: 'setStatus', message: 'Applied 2 fixes.' });
  const frame = renderFrame(state, buildVisibleRows(state), { cols: 90, termRows: 15, color: false });
  assert.match(frame, /Applied 2 fixes\..*#a123/);
});

test('expanding all keeps the selected child, collapsing all returns to its parent', () => {
  const report = parseCheckJsonToTuiFindings(sampleJson(), process.cwd());
  let state = createInitialTuiState(process.cwd(), report);
  state = applyAction(state, { type: 'bottom' });
  state = applyAction(state, { type: 'toggle' });
  state = applyAction(state, { type: 'move', delta: 1 });
  const rows = buildVisibleRows(state);
  const selected = rows[state.cursor];
  state = applyAction(state, { type: 'expandAll' }, 2, rows);
  assert.deepEqual(buildVisibleRows(state)[state.cursor], selected);
  assert.ok(state.cursor >= state.scrollTop && state.cursor < state.scrollTop + 2);
  state = applyAction(state, { type: 'collapseAll' }, 2);
  const parent = buildVisibleRows(state)[state.cursor];
  assert.equal(parent.kind, 'group');
  assert.equal(parent.label, 'performance/missing-index');
});

test('file groups distinguish project findings and sort line and column numbers numerically', () => {
  const findings = [
    { ruleId: 'slow', id: 'global' },
    { ruleId: 'slow', id: 'later', file: 'Project', line: 10 },
    { ruleId: 'slow', id: 'second', file: 'Project', line: 2, column: 10 },
    { ruleId: 'slow', id: 'first', file: 'Project', line: 2, column: 3 },
  ];
  const report = parseCheckJsonToTuiFindings(JSON.stringify({ performance: { findings } }), process.cwd());
  let state = createInitialTuiState(process.cwd(), report);
  state = applyAction(state, { type: 'setMode', mode: 'file' });
  assert.equal(buildVisibleRows(state).length, 2);
  const expanded = applyAction(state, { type: 'toggle' });
  const ids = buildVisibleRows(expanded).flatMap((row) => (row.kind === 'finding' ? [row.finding.id] : []));
  assert.deepEqual(ids, ['first', 'second', 'later']);
});

function openFirstFindingDetail(json: string, dir = process.cwd()) {
  const report = parseCheckJsonToTuiFindings(json, dir);
  let state = createInitialTuiState(dir, report);
  state = applyAction(state, { type: 'toggle' });
  state = applyAction(state, { type: 'move', delta: 1 });
  state = applyAction(state, { type: 'toggle' });
  return { report, state };
}

test('terminal layout respects actual height and cell width in both color modes', () => {
  const { state } = openFirstFindingDetail(
    singleFindingJson('performance', {
      ruleId: 'repeated-work',
      file: 'src/報告.ts',
      line: 4,
      message: '表格\t👩🏽‍💻 cafe\u0301 '.repeat(24),
    }),
  );
  const rows = buildVisibleRows(state);
  for (const color of [false, true]) {
    for (const [cols, termRows] of [
      [8, 2],
      [20, 4],
      [20, 6],
      [32, 8],
      [42, 14],
      [100, 24],
      [154, 38],
    ]) {
      const frame = renderFrame(state, rows, { cols, termRows, color });
      const lines = stripVTControlCharacters(frame).split('\n');
      assert.equal(lines.length, termRows);
      assert.ok(
        lines.every((line) => cellWidth(line) <= cols),
        `Overflow in ${cols}x${termRows}`,
      );
      assert.ok(frame.isWellFormed());
      assert.ok(!frame.includes('\t'));
      if (cols === 32) assert.ok(frame.includes('[/] 1-1/'), 'keep the detail scroll hint visible');
      if (canRenderFrame(cols, termRows)) {
        assert.ok(
          lines.some((line) => line.startsWith('▌')),
          'selection must remain visible',
        );
      }
    }
  }
});

test('wrapping and clipping preserve full graphemes and double-width glyphs', () => {
  assert.equal(cellWidth('表👩🏽‍💻e\u0301'), 5);
  assert.equal(fit('foo👩🏽‍💻bar', 5), 'foo…');
  assert.equal(fit('foo👩🏽‍💻bar', 6), 'foo👩🏽‍💻…');
  assert.deepEqual(wrapLine('表格👩🏽‍💻e\u0301', 3), ['表', '格', '👩🏽‍💻e\u0301']);
});

test('the review pane shows edits at the end of long changed lines', () => {
  const prefix = 'same text '.repeat(6);
  const changes = [{ file: 'index.ts', line: 1, before: prefix + 'oldSuffix', after: prefix + 'newSuffix' }];
  const { state } = openFirstFindingDetail(
    singleFindingJson('performance', {
      ruleId: 'slow',
      id: 'long-change',
      message: 'Replace tail',
      fix: { changes, safety: 'unsafe' },
    }),
  );
  const frame = renderFrame(state, buildVisibleRows(state), { cols: 48, termRows: 36 });
  assert.match(frame, /oldSuffix/);
  assert.match(frame, /newSuffix/);
});

test('detail scroll reverses immediately after overscroll and clamps again on resize', () => {
  const message = Array.from({ length: 12 }, (_, index) => `Message line ${index + 1}`).join('\n');
  const { state } = openFirstFindingDetail(singleFindingJson('performance', { ruleId: 'long', message }));
  const rows = buildVisibleRows(state);
  const options = { cols: 100, termRows: 14 };
  const bottom = applyAction(state, { type: 'scrollDetail', delta: 99 });
  assert.match(renderFrame(bottom, rows, options), /Message line 12/);
  const up = applyAction(bottom, { type: 'scrollDetail', delta: -1 });
  assert.doesNotMatch(renderFrame(up, rows, options), /Message line 12/);
  renderFrame(up, rows, { ...options, termRows: 48 });
  assert.equal(up.detailScroll, 0);
});

test('narrow screens preserve the location suffix, active mode, search cursor and paged help', () => {
  const findings = [{ ruleId: 'slow', file: 'packages/project/src/feature/db.ts', line: 123, id: 'long-finding-id' }];
  const report = parseCheckJsonToTuiFindings(JSON.stringify({ performance: { findings } }), process.cwd());
  const state = applyAction(createInitialTuiState(process.cwd(), report), { type: 'setMode', mode: 'flat' });
  const rows = buildVisibleRows(state);
  const size = { cols: 28, termRows: 7 };
  const frame = stripVTControlCharacters(renderFrame(state, rows, size));
  assert.match(frame, /\[flat\]/);
  assert.match(frame, /db\.ts:123/);
  assert.match(stripVTControlCharacters(renderFrame(state, rows, { ...size, cols: 48 })), /db\.ts:123.*slow/);
  const search = { ...state, searchActive: true, query: 'very long path ending in 結果' };
  assert.match(stripVTControlCharacters(renderFrame(search, [], size)), /….*結果▌/);
  const help = { ...state, helpOpen: true, helpOffset: Number.MAX_SAFE_INTEGER };
  const last = stripVTControlCharacters(renderFrame(help, rows, size));
  assert.match(last, /Ctrl\+C abort/);
  assert.ok(help.helpOffset > 0 && help.helpOffset < 100);
  for (const cols of [20, 28, 48, 90]) {
    const resized = stripVTControlCharacters(renderFrame(help, rows, { cols, termRows: 80 }));
    assert.equal(help.helpOffset, 0);
    for (const line of resized.split('\n')) assert.ok(cellWidth(line) <= cols, line);
  }
});

test('opening detail keeps a low selection in view and help uses the entire body', () => {
  const findings = Array.from({ length: 16 }, (_, index) => ({ ruleId: 'slow', id: index }));
  const report = parseCheckJsonToTuiFindings(JSON.stringify({ performance: { findings } }), process.cwd());
  let state = createInitialTuiState(process.cwd(), report);
  state = applyAction(state, { type: 'setMode', mode: 'flat' });
  state = applyAction(state, { type: 'bottom' });
  state = applyAction(state, { type: 'toggle' });
  const rows = buildVisibleRows(state);
  const options = { cols: 100, termRows: 20 };
  renderFrame(state, rows, options);
  assert.equal(state.scrollTop + layoutHeights(options.termRows, true).listHeight, rows.length);
  state = applyAction(state, { type: 'toggleHelp' });
  const help = renderFrame(state, rows, options);
  assert.match(help, /Toggle help/);
  assert.doesNotMatch(help, /Detail & Suggested Fix/);
});

test('renderFrame surfaces suggestedRecipe in the detail pane', () => {
  const { state } = openFirstFindingDetail(
    singleFindingJson('maintainability', {
      ruleId: 'unused-export',
      id: 'm1',
      level: 'warn',
      file: 'src/types.ts',
      line: 3,
      message: 'Unused type export',
      suggestedRecipe: 'verified-private-types',
    }),
  );

  const frame = renderFrame(state, buildVisibleRows(state), { cols: 110, termRows: 20, color: false });
  assert.ok(frame.includes('[Recipe: npx loadwise fix --all --recipe verified-private-types --dry-run]'));
  assert.ok(!frame.includes('Manual fix'));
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
  const { state } = openFirstFindingDetail(
    singleFindingJson('maintainability', {
      ruleId: 'unused-export',
      id: 'w1',
      level: 'warn',
      file: 'src/a.ts',
      line: 1,
      message: longMessage,
    }),
  );

  const frame = renderFrame(state, buildVisibleRows(state), { cols: 60, termRows: 20, color: false });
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
  state = applyAction(state, { type: 'markFixed', checkerShort: 'sec', ids: new Set(['sec1']) });
  assert.equal(state.counts.fixed, 1);
  assert.equal(state.counts.fixable, 0);
});

test('renderFrame displays source context, recipe badge, and sub-bar counts, and clipboard formatter includes details', () => {
  const { report, state } = openFirstFindingDetail(
    singleFindingJson('maintainability', {
      ruleId: 'unused-export',
      id: 'r1',
      level: 'warn',
      file: 'src/types.ts',
      line: 3,
      message: 'Unused type export',
      suggestedRecipe: 'verified-private-types',
    }),
  );

  const snippet = ['  2 │ const x = 1;', '▶ 3 │ export type Foo = string;', '  4 │ const y: Foo = "a";'];
  const frame = renderFrame(state, buildVisibleRows(state), {
    cols: 110,
    termRows: 22,
    color: false,
    sourceSnippet: () => snippet,
  });
  assert.ok(frame.includes('0 fixable · 1 recipe · 0 manual'));
  assert.ok(frame.includes('[recipe]'));
  assert.ok(frame.includes('Source context:'));
  assert.ok(frame.includes('▶ 3 │ export type Foo = string;'));

  const copied = formatFindingForClipboard(report.findings[0], snippet);
  assert.ok(copied.includes('maintainability/unused-export'));
  assert.ok(copied.includes('npx loadwise fix --all --recipe verified-private-types --dry-run'));
  assert.ok(copied.includes('▶ 3 │ export type Foo = string;'));
});
