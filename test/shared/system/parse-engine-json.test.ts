import assert from 'node:assert/strict';
import { test } from 'node:test';
import { parseEngineJson } from '../../../lib/shared/system/parse-engine-json.js';

test('engine JSON errors name the operation without quoting scanner output', () => {
  assert.deepEqual(parseEngineJson('{"runs":[]}', 'the fix scan'), { runs: [] });
  assert.throws(() => parseEngineJson('unreadable scan content', 'the fix scan'), {
    message: 'The scanner returned invalid JSON for the fix scan.',
  });
});
