import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { hashParts } from '../../../lib/shared/reporting/finding-id-hash.js';
import { assignLineFindingIds } from '../../../lib/shared/reporting/finding-ids.js';
import { tempProject } from '../temp-project.js';

test('file-only finding IDs are stable without reading file contents', (context) => {
  const root = tempProject(context, { 'orders.ts': 'refresh();' });
  const file = path.join(root, 'orders.ts');
  const reads = context.mock.method(fs, 'readFileSync');
  const finding = { ruleId: 'example', file, message: 'Review.' };
  const [identified] = assignLineFindingIds([finding], root);
  assert.equal(identified.id, hashParts(['example', 'orders.ts', '']));
  assert.ok(!reads.mock.calls.some(({ arguments: [filename] }) => filename === file));
});
