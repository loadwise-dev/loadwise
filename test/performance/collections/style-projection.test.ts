import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';

test('style projections distinguish scalar keys and combination axes from unrelated rows', () => {
  const source = `
    type Styles = Record<string,string | string[]> & {className: string};
    declare function combinations(values: string[][]): string[][];
    export function variants(styles: Styles, rows: string[][]) {
      const axes = Object.keys(styles).filter(key=>Array.isArray(styles[key]));
      const fixed = Object.keys(styles).filter(key=>!Array.isArray(styles[key]));
      const defaults = fixed.reduce((out,key)=>({...out,[key]:styles[key]}),{});
      const choices = combinations(axes.map(key=>styles[key]) as string[][]);
      return choices.map(row=>row.reduce((out,value,index)=>({...out,[axes[index]]:value}),{}));
    }`;
  const results = (text: string) =>
    lint(text)
      .filter((f) => f.ruleId === 'reduce-copy-accumulator')
      .map((f) => !!f.contextualReason);
  assert.deepEqual(results(source), [true, true]);
  assert.deepEqual(results(source.replace('className:', 'title:')), [false, false]);
  assert.deepEqual(results(source.replace('choices.map', 'rows.map')), [true, false]);
  assert.deepEqual(results(source.replace('axes.map(key=>styles[key])', 'axes.map(()=>rows[0])')), [true, false]);
  assert.deepEqual(results(source.replace('const defaults', 'axes.push("other");fixed.push("other");const defaults')), [
    false,
    false,
  ]);
});
