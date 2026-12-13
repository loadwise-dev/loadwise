import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import {
  createManifestReader,
  createScanCache,
  withManifestInventory,
} from '../../lib/reliability/manifest-snapshot.js';

test('a package.json saved with a byte order mark is read as its JSON value', (context) => {
  const filename = path.join(tempDirectory(context, 'loadwise-manifest-snapshot-'), 'package.json');
  fs.writeFileSync(filename, '\uFEFF{"type":"module"}');
  assert.deepEqual(createManifestReader()(filename), { type: 'module' });
});

test('a scan cache computes each key once per scan and afresh in the next scan or outside one', () => {
  const cache = createScanCache<number>();
  let reads = 0;
  const read = () => ++reads;
  withManifestInventory(() => {
    assert.equal(cache('app', read), 1);
    assert.equal(cache('app', read), 1);
    assert.equal(cache('other', read), 2);
  });
  withManifestInventory(() => assert.equal(cache('app', read), 3));
  assert.equal(cache('app', read), 4);
  assert.equal(cache('app', read), 5);
});
