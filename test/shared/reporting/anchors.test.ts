import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { readAnchors } from '../../../lib/shared/reporting/anchors.js';
import { hashParts } from '../../../lib/shared/reporting/finding-id-hash.js';
import { assignLineFindingIds } from '../../../lib/shared/reporting/finding-ids.js';
import { tempProject } from '../temp-project.js';

test('the first occurrence of a repeated location keeps its normalized line', () => {
  const file = path.resolve('virtual-orders.ts');
  const site = { file, line: 2, column: 3 };
  const texts = { [file]: 'function orders() {\n  refresh();\n}' };
  const [first, skipped, repeated] = readAnchors([site, { file }, site], { texts });
  assert.ok(first?.statementLine);
  assert.equal(skipped, undefined);
  assert.equal(repeated?.statementLine, undefined);
  assert.deepEqual(first.declarationPath, ['orders']);
  assert.equal(first.contextFingerprint, repeated?.contextFingerprint);
});

test('source anchors resolve the supplied text under its relative key', () => {
  const file = 'virtual-invoices.ts';
  const texts = { [file]: 'function invoices() {\n  refresh();\n}' };
  const [site] = readAnchors([{ file, line: 2 }], { texts });
  assert.deepEqual(site?.declarationPath, ['invoices']);
  assert.ok(site?.statementLine);
});

test('file-only finding IDs are stable without reading file contents', (context) => {
  const root = tempProject(context, { 'orders.ts': 'refresh();' });
  const file = path.join(root, 'orders.ts');
  const reads = context.mock.method(fs, 'readFileSync');
  const finding = { ruleId: 'example', file, message: 'Review.' };
  const [identified] = assignLineFindingIds([finding], root);
  assert.equal(identified.id, hashParts(['example', 'orders.ts', '']));
  assert.ok(!reads.mock.calls.some(({ arguments: [filename] }) => filename === file));
});
