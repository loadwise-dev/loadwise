import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { createPolyglotSelectionReader } from '../../lib/editor/polyglot-selection.js';
import { tempProject } from '../shared/temp-project.js';

const stampTimeoutMilliseconds = 60_000;

test('polyglot selection changes when Git excludes or the project policy change', async (context) => {
  const root = tempProject(context, { 'queue.py': 'print("ready")\n', 'orders.ts': 'export const orders = [];\n' });
  const git = (...args: string[]) => execFileSync('git', args, { cwd: root, windowsHide: true });
  git('init', '--quiet');
  const configured = path.join(root, 'global-ignore');
  git('config', 'core.excludesFile', configured);
  const exclude = path.join(root, '.git', 'info', 'exclude');
  const policy = path.join(root, 'loadwise.config.json');
  // Each stamp starts two Git processes. On a loaded Windows stress runner one stamp ran out a 5 s deadline and
  // returned no stamp, so this test about which inputs change the stamp allows far longer.
  const read = createPolyglotSelectionReader(root, stampTimeoutMilliseconds);
  const stamp = async () => (await read(new AbortController().signal))?.content;
  const original = await stamp();
  assert.ok(original);
  fs.appendFileSync(path.join(root, 'orders.ts'), '// a TS-only edit\n');
  assert.equal(await stamp(), original);
  fs.writeFileSync(exclude, 'queue.py\n');
  const local = await stamp();
  assert.ok(local && local !== original);
  fs.writeFileSync(configured, 'queue.py\n');
  const user = await stamp();
  assert.ok(user && user !== local);
  fs.writeFileSync(policy, '{"ignore":["queue.py"]}');
  const loadwise = await stamp();
  assert.ok(loadwise && loadwise !== user);

  const python = path.join(root, 'queue.py');
  const { atime, mtime } = fs.statSync(python);
  fs.writeFileSync(python, 'print("later")\n');
  fs.utimesSync(python, atime, mtime);
  const changed = await stamp();
  assert.ok(changed && changed !== loadwise);
});

test('polyglot selection changes when a loadwise.config.jsonc policy changes', async (context) => {
  const root = tempProject(context, { 'queue.py': 'print("ready")\n' });
  const read = createPolyglotSelectionReader(root, stampTimeoutMilliseconds);
  const stamp = async () => (await read(new AbortController().signal))?.content;
  const original = await stamp();
  assert.ok(original);
  fs.writeFileSync(path.join(root, 'loadwise.config.jsonc'), '{ "ignore": ["queue.py"] } // skip the queue');
  const created = await stamp();
  assert.ok(created && created !== original);
  fs.writeFileSync(path.join(root, 'loadwise.config.jsonc'), '{ "ignore": [] }');
  const edited = await stamp();
  assert.ok(edited && edited !== created);
});

test('polyglot selection bounds the total bytes read across files', async (context) => {
  const root = tempProject(context, {});
  const source = Buffer.alloc(1024 * 1024);
  for (let index = 0; index < 9; index++) fs.writeFileSync(path.join(root, `queue-${index}.py`), source);
  const read = createPolyglotSelectionReader(root, 5_000);
  assert.equal(await read(new AbortController().signal), undefined);
});
