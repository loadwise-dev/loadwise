import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { temporarySibling, writeFileAtomic } from '../../../lib/shared/system/atomic-write.js';
import { tempDirectory } from '../temp-project.js';

test('temporarySibling names a unique hidden .tmp file in the same directory', () => {
  const target = path.join('repo', 'src', 'report.json');
  const first = temporarySibling(target);
  assert.equal(path.dirname(first), path.dirname(target));
  assert.match(path.basename(first), /^\.report\.json\.[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\.tmp$/);
  assert.notEqual(temporarySibling(target), first);
});

test('atomic writes leave room for a UUID beside a near-limit UTF-8 basename', (context) => {
  const root = tempDirectory(context);
  const target = path.join(root, '界'.repeat(81) + '.json');
  const sibling = temporarySibling(target);
  assert.equal(path.dirname(sibling), root);
  assert.ok(Buffer.byteLength(path.basename(sibling)) <= 255);
  assert.notEqual(temporarySibling(target), sibling);
  writeFileAtomic(target, 'first');
  writeFileAtomic(target, 'second');
  assert.equal(fs.readFileSync(target, 'utf8'), 'second');
  assert.deepEqual(fs.readdirSync(root), [path.basename(target)]);
});
