import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { spawnSync } from 'node:child_process';
import { packagePath } from '../../../lib/shared/package-root.js';
import { pillars } from '../../../lib/shared/reporting/pillars.js';
import { tempDirectory } from '../temp-project.js';

test('the shipped outcomes schema describes checker, ID, status and evidence to producers', () => {
  const printed = spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), 'agent', 'instructions'], {
    encoding: 'utf8',
  });
  assert.equal(printed.status, 0, printed.stderr);
  assert.match(printed.stdout, /schema\/loadwise\.outcomes\.schema\.json/);

  const schema = JSON.parse(fs.readFileSync(packagePath('schema/loadwise.outcomes.schema.json'), 'utf8'));
  assert.deepEqual(schema.required, ['outcomes']);
  assert.equal(schema.properties.outcomes.type, 'array');
  const entry = schema.properties.outcomes.items;
  assert.equal(entry.type, 'object');
  assert.deepEqual(entry.required, ['checker', 'id', 'status', 'evidence']);
  assert.deepEqual(
    [...entry.properties.checker.enum].sort(),
    pillars.flatMap(({ name, jsonKey }) => [name, jsonKey]).sort(),
  );
  assert.deepEqual(entry.properties.status.enum, ['fixed', 'verified', 'intentional', 'false-positive', 'deferred']);
  const accepts = (outcome: Record<string, unknown>) =>
    entry.required.every((key: string) => typeof outcome[key] === 'string') &&
    entry.properties.checker.enum.includes(outcome.checker) &&
    entry.properties.status.enum.includes(outcome.status) &&
    ['id', 'evidence'].every((key) => new RegExp(entry.properties[key].pattern).test(String(outcome[key])));

  const outcome = {
    checker: 'perf',
    id: 'sample-id',
    status: 'verified',
    evidence: 'The scoped rescan reported no finding.',
  };
  assert.ok(accepts(outcome));
  assert.ok(accepts({ ...outcome, checker: 'performance' }));
  for (const invalid of [
    { ...outcome, checker: 'lint' },
    { ...outcome, status: 'closed' },
    { ...outcome, id: 'sample-id\n' },
    { ...outcome, evidence: undefined },
    { ...outcome, evidence: '  ' },
  ])
    assert.equal(accepts(invalid), false);
});

test('linked storage names the setting and leaves established direct storage usable', (context) => {
  const directory = tempDirectory(context, 'loadwise-receipt-storage-');
  const project = path.join(directory, 'project');
  const state = path.join(directory, 'state');
  const linked = path.join(directory, 'linked-state');
  fs.mkdirSync(project, { mode: 0o700 });
  fs.writeFileSync(path.join(project, 'package.json'), '{}');
  fs.mkdirSync(state, { mode: 0o700 });
  const windows = process.platform === 'win32';
  fs.symlinkSync(state, linked, windows ? 'junction' : 'dir');
  const variable = windows ? 'LOCALAPPDATA' : 'XDG_STATE_HOME';
  const agent = (folder: string, ...args: string[]) =>
    spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), 'agent', ...args], {
      cwd: project,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '0', [variable]: folder },
    });

  for (const command of ['history', 'pending']) {
    const refused = agent(linked, command);
    assert.equal(refused.status, 2, refused.stdout);
    assert.match(refused.stderr, new RegExp('Linked Loadwise state base.*' + variable));
  }
  assert.deepEqual(fs.readdirSync(state), []);

  const direct = agent(state, 'history');
  assert.equal(direct.status, 0, direct.stderr);
  assert.equal(JSON.parse(direct.stdout).enabled, false);
});
