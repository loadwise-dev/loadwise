import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';

test('copying reducers distinguish repeated growth from bounded and in-place variants', () => {
  const lines: string[] = [];
  const expected: number[] = [];
  for (const method of ['reduce', 'reduceRight']) {
    for (const input of ['items', 'items.slice(1)', 'items.slice(-4)', 'items.slice(2,5)']) {
      for (const step of [
        '[...out,item]',
        'out.concat(item)',
        'i === 0 ? [...out,item] : out',
        '(out.push(item),out)',
      ]) {
        lines.push(
          `export function build${lines.length}(items:number[]){return ${input}.${method}<number[]>((out,item,i)=>${step},[])}`,
        );
        if (
          (input === 'items' || input === 'items.slice(1)') &&
          (step.startsWith('[') || step.startsWith('out.concat'))
        )
          expected.push(lines.length);
      }
    }
  }
  const matches = lint(lines.join('\n')).filter((f) => f.ruleId === 'reduce-copy-accumulator');
  assert.equal(matches.length, 16);
  assert.deepEqual(
    matches
      .filter((f) => !f.contextualReason)
      .map((f) => f.line ?? -1)
      .sort((a, b) => a - b),
    expected,
  );
  assert.deepEqual(
    matches
      .filter((f) => f.contextualReason)
      .map((f) => f.line ?? -1)
      .sort((a, b) => a - b),
    [9, 10, 13, 14, 25, 26, 29, 30],
  );
});
