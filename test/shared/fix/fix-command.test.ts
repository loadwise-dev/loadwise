import assert from 'node:assert/strict';
import test from 'node:test';
import { fixAllCommand } from '../../../lib/shared/fix/fix-command.js';

test('standalone and shared Go reports reproduce the engine in each direct fix command', () => {
  for (const command of ['perf', 'rel', 'a11y']) {
    const values = { workspace: [], engine: 'go' };
    const expected = `npx loadwise ${command} --engine go 'app source.ts'`;
    assert.equal(fixAllCommand(command, undefined, ['app source.ts'], values), expected);
    const shared = { ...values, with: command === 'perf' ? 'rel' : 'perf' };
    assert.equal(fixAllCommand(command, undefined, ['app source.ts'], shared), expected);
  }
});

test('other direct and shared engine choices keep their existing fix commands', () => {
  for (const command of ['perf', 'rel']) {
    const base = `npx loadwise ${command} -p app`;
    assert.equal(fixAllCommand(command, 'app', [], { workspace: [], native: true }), base + ' --engine native');
    for (const engine of [undefined, 'js', 'auto']) {
      const values = { workspace: [], engine };
      assert.equal(fixAllCommand(command, 'app', [], values), engine ? base + ' --engine ' + engine : base);
      const shared = { ...values, with: command === 'perf' ? 'rel' : 'perf' };
      assert.equal(fixAllCommand(command, 'app', [], shared), base + ' --engine js');
    }
  }
  assert.equal(fixAllCommand('a11y', 'app', [], { workspace: [], with: 'perf' }), 'npx loadwise a11y -p app');
});
