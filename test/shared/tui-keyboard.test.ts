import assert from 'node:assert/strict';
import test from 'node:test';
import { navigationAction, searchAction } from '../../lib/shared/tui/keyboard.js';

test('Home and End jump to list bounds, Shift+Tab cycles backwards', () => {
  assert.deepEqual(navigationAction('', { name: 'home' }, 10), navigationAction('g', {}, 10));
  assert.deepEqual(navigationAction('', { name: 'end' }, 10), navigationAction('G', {}, 10));
  assert.deepEqual(navigationAction('', { name: 'tab', shift: true }, 10), { type: 'cycleMode', direction: -1 });
  assert.deepEqual(navigationAction('', { name: 'tab' }, 10), { type: 'cycleMode' });
});

test('search removes a whole grapheme on backspace', () => {
  for (const suffix of ['x', 'e\u0301', '👩‍💻', '🇪🇬', 'مُ']) {
    assert.deepEqual(searchAction('file' + suffix, '', { name: 'backspace' }), { type: 'setQuery', query: 'file' });
  }
  assert.deepEqual(searchAction('', '', { name: 'backspace' }), { type: 'setQuery', query: '' });
});

test('search editing shortcuts leave the prompt open and Ctrl+U still scrolls outside search', () => {
  const query = 'خطأ\u3000src/index.ts  ';
  assert.deepEqual(searchAction(query, '', { name: 'w', ctrl: true }), { type: 'setQuery', query: 'خطأ\u3000' });
  assert.deepEqual(searchAction(query, '', { name: 'u', ctrl: true }), { type: 'setQuery', query: '' });
  assert.deepEqual(navigationAction('', { name: 'u', ctrl: true }, 10), navigationAction('[', {}, 10));
  assert.deepEqual(searchAction(query, '', { name: 'escape' }), { type: 'clearSearch' });
});

test('search accepts printable text and rejects embedded terminal and line controls', () => {
  for (const text of ['', '\x1b[A', 'x\x1b[2J', 'x\x9b1m', 'x\n', 'x\t', '\u2028', '\u202e']) {
    assert.equal(searchAction('file', text, {}), undefined);
  }
  assert.deepEqual(searchAction('file', ' مرحبا 👩‍💻', {}), { type: 'setQuery', query: 'file مرحبا 👩‍💻' });
});
