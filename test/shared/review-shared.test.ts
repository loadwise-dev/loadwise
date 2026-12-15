import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { initAgent } from '../../lib/shared/agent/agent-init.js';
import { tempDirectory } from './temp-project.js';

function tempRoot(context: TestContext) {
  const root = tempDirectory(context, 'loadwise-review-shared-');
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  return root;
}

test('agent init leaves a CLAUDE.md linked to AGENTS.md without a self-import', (context) => {
  const root = tempRoot(context);
  const agents = path.join(root, 'AGENTS.md');
  fs.writeFileSync(agents, '# Team notes\n');
  fs.linkSync(agents, path.join(root, 'CLAUDE.md'));
  initAgent(root);
  const text = fs.readFileSync(agents, 'utf8');
  assert.ok(text.startsWith('# Team notes\n'));
  assert.ok(text.includes('<!-- loadwise:agent:start -->'));
  assert.ok(!text.split('\n').includes('@AGENTS.md'), 'AGENTS.md must not import itself');
  assert.equal(fs.readFileSync(path.join(root, 'CLAUDE.md'), 'utf8'), text);
  assert.equal(fs.statSync(agents).nlink, 2);
  assert.deepEqual(initAgent(root), []);
});

test('agent init rejects any third alias or an unrelated two-name link', (context) => {
  const root = tempRoot(context);
  const agents = path.join(root, 'AGENTS.md');
  const unrelated = path.join(tempRoot(context), 'other.md');
  fs.writeFileSync(unrelated, 'untouched');
  fs.linkSync(unrelated, agents);
  assert.throws(() => initAgent(root), /hard-linked/);
  fs.linkSync(agents, path.join(root, 'CLAUDE.md'));
  assert.throws(() => initAgent(root), /hard-linked/);
  assert.equal(fs.readFileSync(unrelated, 'utf8'), 'untouched');
});

test('a failed flush restores both linked instruction names', (context) => {
  const root = tempRoot(context);
  const agents = path.join(root, 'AGENTS.md');
  const claude = path.join(root, 'CLAUDE.md');
  fs.writeFileSync(agents, 'existing');
  fs.linkSync(agents, claude);
  context.mock.method(
    fs,
    'fsyncSync',
    () => {
      throw new Error('flush failed');
    },
    { times: 1 },
  );
  assert.throws(() => initAgent(root), /flush failed/);
  for (const name of [agents, claude]) assert.equal(fs.readFileSync(name, 'utf8'), 'existing');
});
