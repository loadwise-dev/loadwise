import assert from 'node:assert/strict';
import { Readable } from 'node:stream';
import test from 'node:test';
import { ChildOutput } from '../../../lib/shared/reporting/child-output.js';

test('child output accepts split UTF-8 sequences at the exact byte boundary', async () => {
  const text = 'أب🌐';
  const output = new ChildOutput(8);
  const bytes = [...Buffer.from(text)].map((byte) => Buffer.from([byte]));
  const stream = Readable.from(bytes, { objectMode: false }).setEncoding('utf8');
  for await (const chunk of stream) assert.equal(output.append(chunk), false);
  assert.equal(output.value, text);
});

test('overflow retains a valid contiguous prefix and only requests one termination', () => {
  const output = new ChildOutput(10);
  assert.equal(output.append('first '), false);
  assert.equal(output.append('أ🌐'), true);
  assert.equal(output.append('x'), false);
  assert.equal(output.value, 'first أ\nChecker diagnostics truncated at 10 bytes.\n');
});
