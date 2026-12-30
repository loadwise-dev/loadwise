import type { Key } from 'node:readline';
import type { TuiAction } from './state.js';

const detailStep = 3;
const graphemes = new Intl.Segmenter(undefined, { granularity: 'grapheme' });
const searchControls = /[\p{Cc}\p{Bidi_Control}\p{Zl}\p{Zp}]/u;
const shortcuts = new Map<string, TuiAction>([
  ['k', { type: 'move', delta: -1 }],
  ['j', { type: 'move', delta: 1 }],
  ['l', { type: 'expandOrDetail' }],
  ['g', { type: 'top' }],
  ['G', { type: 'bottom' }],
  ['n', { type: 'jumpFinding', delta: 1 }],
  ['N', { type: 'jumpFinding', delta: -1 }],
  ['[', { type: 'scrollDetail', delta: -detailStep }],
  [']', { type: 'scrollDetail', delta: detailStep }],
  ['a', { type: 'toggleAllGroups' }],
  ['1', { type: 'setMode', mode: 'rule' }],
  ['2', { type: 'setMode', mode: 'file' }],
  ['3', { type: 'setMode', mode: 'flat' }],
  ['0', { type: 'resetFilters' }],
  ['/', { type: 'startSearch' }],
  ['s', { type: 'cycleSeverity' }],
  ['c', { type: 'cycleChecker' }],
  ['x', { type: 'toggleFixable' }],
  ['?', { type: 'toggleHelp' }],
  ['h', { type: 'toggleHelp' }],
]);
const namedKeys = new Map<string, TuiAction>([
  ['home', { type: 'top' }],
  ['end', { type: 'bottom' }],
  ['up', { type: 'move', delta: -1 }],
  ['down', { type: 'move', delta: 1 }],
  ['left', { type: 'collapseOrParent' }],
  ['right', { type: 'expandOrDetail' }],
  ['return', { type: 'toggle' }],
  ['enter', { type: 'toggle' }],
  ['space', { type: 'toggle' }],
  ['tab', { type: 'cycleMode' }],
]);

export function navigationAction(text: string, key: Key, listHeight: number): TuiAction | undefined {
  if (key.ctrl && key.name === 'u') return shortcuts.get('[');
  if (key.ctrl && key.name === 'd') return shortcuts.get(']');
  if (key.shift && key.name === 'tab') return { type: 'cycleMode', direction: -1 };
  if (key.name === 'pageup') return { type: 'move', delta: -listHeight };
  if (key.name === 'pagedown') return { type: 'move', delta: listHeight };
  return namedKeys.get(key.name ?? '') ?? shortcuts.get(text);
}

export function searchAction(query: string, text: string, key: Key): TuiAction | undefined {
  if (key.name === 'escape') return { type: 'clearSearch' };
  if (key.name === 'return' || key.name === 'enter') return { type: 'endSearch' };
  if (key.ctrl && key.name === 'u') return { type: 'setQuery', query: '' };
  if (key.ctrl && key.name === 'w') {
    let start = query.trimEnd().length;
    while (start > 0 && !/\s/u.test(query[start - 1])) start--;
    return { type: 'setQuery', query: query.slice(0, start) };
  }
  if (key.name === 'backspace') {
    const last = graphemes.segment(query).containing(query.length - 1);
    return { type: 'setQuery', query: query.slice(0, last?.index ?? 0) };
  }
  if (text && !key.ctrl && !key.meta && !searchControls.test(text)) return { type: 'setQuery', query: query + text };
}
