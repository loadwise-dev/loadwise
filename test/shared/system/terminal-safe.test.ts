import assert from 'node:assert/strict';
import test from 'node:test';
import { terminalPrinter, terminalSafe } from '../../../lib/shared/system/terminal-safe.js';

test('control characters print as a placeholder; newlines, tabs and CRLF line ends stay', () => {
  assert.equal(terminalSafe('a\u001b[2Jb'), 'a\uFFFD[2Jb');
  assert.equal(terminalSafe('bell\u0007 del\u007f c1\u009b'), 'bell\uFFFD del\uFFFD c1\uFFFD');
  assert.equal(terminalSafe('one\ttwo\nthree'), 'one\ttwo\nthree');
  assert.equal(terminalSafe('line\r\nnext\r'), 'line\r\nnext\r');
  assert.equal(terminalSafe('shown\rhidden'), 'shown\uFFFDhidden');
  assert.equal(terminalSafe('naïve 名前 \u200b'), 'naïve 名前 \u200b');
});

test('a terminal printer passes each sanitized line on', () => {
  const lines: string[] = [];
  const print = terminalPrinter((line) => lines.push(line));
  print('x\u001b]0;title\u0007');
  assert.deepEqual(lines, ['x\uFFFD]0;title\uFFFD']);
});

test('terminal text neutralizes bidirectional formatting controls in locations', () => {
  assert.equal(terminalSafe('workspace/\u202Emain.ts:\u20669'), 'workspace/\uFFFDmain.ts:\uFFFD9');
});
