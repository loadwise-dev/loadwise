import assert from 'node:assert/strict';
import test from 'node:test';
import { filterColumns } from '../../lib/performance/db/plan-estimates.js';

test('plan filters distinguish quoted columns, array casts and wrapped expressions', () => {
  assert.deepEqual(filterColumns('((("a""b")::numeric(10, 2) >= 2) AND (ids)::integer[] = $1 AND lower(email) = $2)'), {
    equality: ['ids'],
    range: ['a"b'],
  });
});
