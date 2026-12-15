import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { hoistAnchor } from '../../lib/performance/site-fixes/hoisting.js';
import { requireOnlyChange, scanWithFixes } from './site-fix-helpers.js';

test('await hoisting respects short circuit assignments and earlier bindings', () => {
  for (const statement of [
    'value &&= await load()',
    'value ||= await load()',
    'value ??= await load()',
    'const id=1, result=await load(id)',
  ]) {
    const source = ts.createSourceFile('app.ts', statement, ts.ScriptTarget.Latest, true);
    const awaited = ts.forEachChild(source, function find(node): ts.AwaitExpression | undefined {
      return ts.isAwaitExpression(node) ? node : ts.forEachChild(node, find);
    });
    assert.ok(awaited);
    assert.equal(hoistAnchor(awaited), undefined, statement);
  }
});

test('forEach rewrites preserve conditional precedence and avoid binding hazards', (context) => {
  const { findings } = scanWithFixes(context, {
    'app.ts': `declare function load(id:number):Promise<number>;
export async function run(items:number[], item:number[]) {
  items.forEach(async id => (await load(id)) ? load(1) : load(2));
  item.forEach(async item => { await load(item); });
  items.forEach(async id => { [id] = [await load(id)]; });
}`,
  });
  const floating = findings.filter((finding) => finding.ruleId === 'floating-promise');
  assert.equal(floating.length, 3);
  assert.match(requireOnlyChange(floating[0]).after, /await \(\(await load\(id\)\) \? load\(1\) : load\(2\)\)/);
  assert.equal(floating[1].fix, undefined);
  assert.equal(floating[2].fix, undefined);
});

test('typed readonly and untyped empty arrays cannot be rewritten to push', (context) => {
  const { findings } = scanWithFixes(context, {
    'app.ts': `export function copy(rows:string[]){
    rows.reduce((acc,row)=>[...acc,row],[] as readonly string[]);
    rows.reduce((acc,row)=>[...acc,row],[]);
    rows.reduce((acc,row)=>[...acc,row],[] as string[]);
  }`,
  });
  assert.deepEqual(
    findings.filter((finding) => finding.ruleId === 'reduce-copy-accumulator').map((finding) => Boolean(finding.fix)),
    [false, false, true],
  );
});
