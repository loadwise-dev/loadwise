import assert from 'node:assert/strict';
import test from 'node:test';
import { main } from '../../../lib/maintainability/cli.js';
import { parseMaintainabilityArguments } from '../../../lib/maintainability/cli/scan-arguments.js';

test('maintainability CLI accepts both engine option forms and preserves the directory', () => {
  for (const engine of ['go', 'js', 'auto']) {
    const parsed = parseMaintainabilityArguments(['src', '--engine', engine]);
    assert.equal(parsed.values.engine, engine);
    assert.deepEqual(parsed.positionals, ['src']);
    assert.equal(parseMaintainabilityArguments([`--engine=${engine}`]).values.engine, engine);
  }
  assert.equal(parseMaintainabilityArguments(['src', '--json']).values.engine, undefined);
});

test('maintainability CLI rejects invalid engine options before scanning', async () => {
  for (const engine of ['native', 'turbo', 'GO', '']) {
    await assert.rejects(() => main(['--engine', engine]), { message: '--engine must be auto, js or go.' });
  }
  await assert.rejects(() => main(['--engine']), /--engine/);
});
