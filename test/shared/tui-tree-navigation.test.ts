import assert from 'node:assert/strict';
import test from 'node:test';
import {
  applyAction,
  buildVisibleRows,
  createInitialTuiState,
  parseCheckJsonToTuiFindings,
  prepareRows,
} from '../../lib/shared/tui/state.js';

function initialState(ids = ['first', 'second']) {
  const findings = ids.map((id, index) => ({
    id,
    ruleId: 'missing-index',
    level: 'warn',
    file: index < 2 ? 'src/orders.ts' : 'src/users.ts',
    line: index + 1,
    message: id,
  }));
  const report = parseCheckJsonToTuiFindings(JSON.stringify({ performance: { findings } }), process.cwd());
  return createInitialTuiState(process.cwd(), report);
}

const right = { type: 'expandOrDetail' } as const;

test('a large report reuses grouped findings without changing prior frames or losing selection', () => {
  const state = initialState(Array.from({ length: 5000 }, (_, index) => String(index)));
  const rowsForGroups = prepareRows(state);
  const collapsed = rowsForGroups(new Set());
  const first = collapsed[0];
  assert.ok(first.kind === 'group');
  const expandedGroups = new Set([first.key]);
  const expanded = rowsForGroups(expandedGroups);
  assert.equal(expanded.length, 5001);
  assert.equal(first.expanded, false);
  const last = { ...state, expandedGroups, cursor: 5000 };
  const file = applyAction(last, { type: 'setMode', mode: 'file' }, 8, expanded);
  const row = buildVisibleRows(file)[file.cursor];
  assert.ok(row.kind === 'finding' && row.finding.id === '4999');
  assert.ok(file.scrollTop <= file.cursor && file.cursor < file.scrollTop + 8);
});
const left = { type: 'collapseOrParent' } as const;

for (const mode of ['rule', 'file'] as const) {
  test(`TUI arrows traverse ${mode} groups in a one-row viewport`, () => {
    const root = applyAction(initialState(), { type: 'setMode', mode });
    const expanded = applyAction(root, right, 1);
    assert.equal(expanded.cursor, 0);
    const child = applyAction(expanded, right, 1);
    assert.equal(buildVisibleRows(child)[child.cursor]?.kind, 'finding');
    assert.equal(child.cursor, 1);
    assert.equal(child.scrollTop, 1);
    assert.equal(child.detailOpen, false);
    const sibling = applyAction(child, { type: 'move', delta: 1 }, 1);
    const parent = applyAction(sibling, left, 1);
    assert.equal(parent.cursor, 0);
    assert.equal(parent.scrollTop, 0);
    assert.equal(buildVisibleRows(parent).length, 3);
    assert.equal(buildVisibleRows(applyAction(parent, left, 1)).length, 1);
  });
}

test('TUI left closes detail without changing the selected flat finding', () => {
  const flat = applyAction(initialState(), { type: 'setMode', mode: 'flat' });
  const last = applyAction(flat, { type: 'bottom' });
  const detail = applyAction(last, right);
  assert.equal(detail.detailOpen, true);
  const closed = applyAction(applyAction(detail, { type: 'scrollDetail', delta: 3 }), left);
  assert.equal(closed.cursor, last.cursor);
  assert.equal(closed.detailOpen, false);
  assert.equal(closed.detailScroll, 0);
});

test('TUI next and previous open only the destination group and wrap in a one-row viewport', () => {
  const root = initialState(['first', 'second', 'third', 'fourth']);
  const files = applyAction(root, { type: 'setMode', mode: 'file' });
  const jump = (state: typeof files, delta: 1 | -1, expected: string) => {
    const rows = buildVisibleRows(state);
    const next = applyAction(state, { type: 'jumpFinding', delta }, 1, rows);
    const selected = buildVisibleRows(next)[next.cursor];
    assert.equal(selected?.kind === 'finding' && selected.finding.id, expected);
    assert.equal(next.scrollTop, next.cursor);
    return next;
  };
  const first = jump(files, 1, 'first');
  assert.equal(first.expandedGroups.size, 1);
  const second = jump(first, 1, 'second');
  assert.equal(second.expandedGroups, first.expandedGroups);
  const third = jump(second, 1, 'third');
  jump(third, -1, 'second');
  const last = jump(files, -1, 'fourth');
  assert.equal(last.expandedGroups.size, 1);
  jump(last, 1, 'first');
  jump(first, -1, 'fourth');
  assert.equal(files.expandedGroups.size, 0);
});

test('TUI previous opens the only collapsed group and ignores empty results', () => {
  const previous = { type: 'jumpFinding', delta: -1 } as const;
  const last = applyAction(initialState(), previous, 1);
  assert.equal(last.cursor, 2);
  const empty = applyAction(initialState([]), previous, 1);
  assert.equal(empty.cursor, 0);
  assert.equal(empty.expandedGroups.size, 0);
});
