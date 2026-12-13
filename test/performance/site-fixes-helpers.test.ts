import assert from 'node:assert/strict';
import test from 'node:test';
import { hasCommentBetween } from '../../lib/performance/site-fixes/helpers.js';

const whole = (text: string) => hasCommentBetween(text, 0, text.length);

test('a comment after a template with a substitution is still found', () => {
  assert.equal(whole('queue.add(`a-${id}`, data /* note */);'), true);
  assert.equal(whole('log(`n=${n}`); // keep'), true);
  assert.equal(whole('log(`${a}-${ { b: 1 }.b }`); // nested braces'), true);
});

test('slashes inside a regular expression or a template are not comments', () => {
  assert.equal(whole('const pattern = /a\\/\\//;'), false);
  assert.equal(whole('const url = `${base}//x`;'), false);
  assert.equal(whole('if (ok) return /\\/*x/.test(path);'), false);
});

test('a division is not mistaken for a regular expression', () => {
  assert.equal(whole('const half = total / 2; // rounded later'), true);
  assert.equal(whole('const ratio = (a + b) / c / d;'), false);
});
