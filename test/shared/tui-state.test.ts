import assert from 'node:assert/strict';
import test from 'node:test';
import {
  applyAction,
  buildVisibleRows,
  createInitialTuiState,
  filterFindings,
  parseCheckJsonToTuiFindings,
} from '../../lib/shared/tui/state.js';

function fixture() {
  const findings = ['alpha', 'alpha', 'beta', 'gamma'].map((ruleId, index) => ({
    id: String(index),
    ruleId,
    file: ruleId + '.ts',
    line: index + 1,
    fix: { safety: 'safe', changes: [{ file: ruleId + '.ts', before: 'old', after: 'new', line: index + 1 }] },
  }));
  const report = parseCheckJsonToTuiFindings(JSON.stringify({ performance: { findings } }), process.cwd());
  return createInitialTuiState(process.cwd(), report);
}

test('TUI cycles modes backwards, resets help paging and preserves equivalent searches', () => {
  let state = applyAction(fixture(), { type: 'cycleMode', direction: -1 });
  assert.equal(state.mode, 'flat');
  state = applyAction(state, { type: 'setQuery', query: 'alpha' });
  state = applyAction(state, { type: 'bottom' });
  state = applyAction(state, { type: 'setQuery', query: ' ALPHA ' });
  assert.equal(state.cursor, 1);
  assert.equal(state.query, ' ALPHA ');
  assert.equal(applyAction(state, { type: 'cycleMode' }).mode, 'rule');
  assert.equal(applyAction({ ...state, helpOffset: 12 }, { type: 'toggleHelp' }).helpOffset, 0);
});

test('fixable-only updates preserve a surviving selection and clamp the empty list', () => {
  let state = applyAction(fixture(), { type: 'toggleFixable' });
  state = applyAction(state, { type: 'expandAll' });
  state = applyAction(state, { type: 'bottom' }, 2);
  const selected = buildVisibleRows(state)[state.cursor];
  state = applyAction(state, { type: 'markFixed', checkerShort: 'perf', ids: new Set(['0', '1']) }, 2);
  assert.deepEqual(buildVisibleRows(state)[state.cursor], selected);
  assert.equal(state.scrollTop, state.cursor - 1);
  assert.equal(state.counts.fixed, 2);
  assert.equal(state.counts.fixable, 2);
  assert.equal(filterFindings(state).length, 2);
  state = applyAction(state, { type: 'markFixed', checkerShort: 'perf', ids: new Set(['2', '3']) }, 2);
  assert.deepEqual(buildVisibleRows(state), []);
  assert.equal(state.cursor, 0);
  assert.equal(state.scrollTop, 0);
});

test('marking the same findings twice keeps counts and cached finding references stable', () => {
  const state = fixture();
  const action = { type: 'markFixed', checkerShort: 'perf', ids: new Set(['0']) } as const;
  const fixed = applyAction(state, action);
  const repeated = applyAction(fixed, action);
  assert.equal(state.counts.fixed, 0);
  assert.equal(state.findings[0].fixed, false);
  assert.equal(repeated.counts.fixed, 1);
  assert.equal(repeated.findings, fixed.findings);
  assert.equal(repeated.counts, fixed.counts);
});
