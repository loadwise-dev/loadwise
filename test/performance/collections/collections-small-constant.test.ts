import assert from 'node:assert/strict';
import { test } from 'node:test';
import { scanWithFixes } from '../site-fix-helpers.js';

const ruleId = 'array-repeated-find';
const entries = (count: number) => Array.from({ length: count }, (_, index) => `{ id: ${index} }`).join(', ');

function lookup(files: Record<string, string>, context: Parameters<typeof scanWithFixes>[0]) {
  return scanWithFixes(context, files).findings.filter((finding) => finding.ruleId === ruleId);
}

const consumer = (collection: string) => `
export function link(ids: number[]) {
  return ids.map((id) => ${collection}.find((entry) => entry.id === id));
}
`;

test('a find over a const array literal of up to 32 entries is contextual', (context) => {
  const [finding, ...rest] = lookup(
    { 'app.ts': `const CATALOGUE = [${entries(20)}];${consumer('CATALOGUE')}` },
    context,
  );
  assert.equal(rest.length, 0);
  assert.match(finding?.contextualReason ?? '', /constant literal of at most 32/);
});

test('a find over Object.values of a const object literal is contextual', (context) => {
  const table = Array.from({ length: 25 }, (_, index) => `k${index}: { id: ${index} }`).join(', ');
  const [finding] = lookup(
    { 'app.ts': `const TABLE = { ${table} };\nconst rows = Object.values(TABLE);${consumer('rows')}` },
    context,
  );
  assert.match(finding?.contextualReason ?? '', /constant literal/);
});

test('a find over a literal above 32 entries, a mutated constant or a parameter stays unmarked', (context) => {
  const large = lookup({ 'app.ts': `const CATALOGUE = [${entries(40)}];${consumer('CATALOGUE')}` }, context);
  assert.equal(large.length, 1);
  assert.doesNotMatch(large[0].contextualReason ?? '', /constant literal/);

  const mutated = lookup(
    { 'app.ts': `const CATALOGUE = [${entries(5)}];\nCATALOGUE.push({ id: 99 });${consumer('CATALOGUE')}` },
    context,
  );
  assert.doesNotMatch(mutated[0].contextualReason ?? '', /constant literal/);

  const parameter = lookup(
    {
      'app.ts': `export function link(ids: number[], rows: { id: number }[]) {
  return ids.map((id) => rows.find((entry) => entry.id === id));
}`,
    },
    context,
  );
  assert.equal(parameter.length, 1);
  assert.doesNotMatch(parameter[0].contextualReason ?? '', /constant literal/);
});
