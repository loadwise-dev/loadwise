import assert from 'node:assert/strict';
import test from 'node:test';
import { cellWidth, fit, fitTail, padRight, wrapLine } from '../../lib/shared/tui/text.js';

test('terminal width respects emoji presentation, combining marks and supplementary kana', () => {
  assert.equal(cellWidth('e\u0301\u200b'), 1);
  assert.equal(cellWidth('\u0301\u200d'), 0);
  assert.equal(cellWidth('x\ufe0f'), 1);
  assert.equal(cellWidth('⌚\ufe0e'), 1);
  assert.equal(cellWidth('©\ufe0f1\ufe0f\u20e3🇯🇵👨‍👩‍👧'), 8);
  assert.equal(cellWidth('表\u{1b001}\u{20000}'), 6);
});

test('clipping reserves one cell for the ellipsis without dropping combining marks', () => {
  assert.equal(fit('e\u0301👩🏽‍💻表', 4), 'e\u0301👩🏽‍💻…');
  assert.equal(fit('x\ufe0f表', 3), 'x\ufe0f表');
  assert.equal(padRight('表表表', 4), '表… ');
  assert.equal(padRight('ab\u0301表', 3), 'ab\u0301…');
  assert.equal(padRight('🇯🇵', 0), '');
});

test('tail clipping preserves the file location and complete trailing clusters', () => {
  assert.equal(fitTail('main.ts:42', 6), '…ts:42');
  assert.equal(fitTail('ab👩🏽‍💻e\u0301', 4), '…👩🏽‍💻e\u0301');
  assert.equal(fitTail('表格', 2), '…');
  assert.equal(fitTail('表格', 4), '表格');
  assert.equal(fitTail('ab', 1), '…');
  assert.equal(fitTail('ab', 0), '');
});

test('word wrapping only drops standalone spaces and preserves exact hard-wrapped content', () => {
  assert.deepEqual(wrapLine('ab \u0301cd', 3), ['ab \u0301', 'cd']);
  assert.deepEqual(wrapLine('ab 👨‍👩‍👧x 表', 4), ['ab', '👨‍👩‍👧x', '表']);
  assert.deepEqual(wrapLine('ab cd ef', 2), ['ab', 'cd', 'ef']);
  assert.deepEqual(wrapLine('表', 1), ['…']);
  assert.deepEqual(wrapLine('', 4), ['']);
  const text = '汉e\u0301👩🏽‍💻 🇯🇵'.repeat(50);
  for (let width = 2; width <= 12; width++) {
    const lines = wrapLine(text, width, false);
    assert.equal(lines.join(''), text);
    assert.ok(lines.every((line) => cellWidth(line) <= width));
  }
});
