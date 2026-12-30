import assert from 'node:assert/strict';
import test from 'node:test';
import { addLcov, totals, type FileCoverage } from '../../scripts/merge-coverage.js';

test('LCOV combines repeated lines across shards without adding hits or counting ignored lines', () => {
  const coverage: FileCoverage = new Map();
  assert.equal(addLcov(coverage, ''), false);
  const first = ['TN:', 'SF:src/app.ts', 'DA:1,2,checksum', 'DA:2,0', 'LH:2', 'LF:3', 'end_of_record'];
  assert.equal(addLcov(coverage, first.join('\r\n')), true);
  assert.equal(addLcov(coverage, 'SF:src/app.ts\nDA:1,1\nDA:3,4\nend_of_record\n'), true);
  assert.deepEqual(totals(coverage), { found: 3, hit: 2 });
  assert.equal(coverage.get('src/app.ts')?.get(1), 2);
});

test('a partially valid LCOV shard cannot conceal missing or invalid lines', () => {
  const valid = 'SF:src/good.ts\nDA:1,1\nend_of_record\n';
  for (const record of [
    'DA:2,0\nend_of_record',
    'SF:\nDA:1,1\nend_of_record',
    'SF:src/app.ts\nDA:2,0',
    'SF:src/app.ts\nSF:src/other.ts\nDA:1,1\nend_of_record',
  ]) {
    assert.throws(() => addLcov(new Map(), valid + record), /LCOV/, record);
  }
  for (const line of ['2,unknown', '0,1', '1,', '1,-1', '1.1,1', '2,1.5', '1e100,1']) {
    assert.throws(() => addLcov(new Map(), valid + `SF:src/app.ts\nDA:${line}\nend_of_record`), /DA:/, line);
  }
});
