import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { hashIgnoredProjectConfigs } from '../../../lib/shared/analysis/scan-cache-project-inputs.js';
import { tempProject } from '../temp-project.js';

test('concurrent marker listings preserve ancestor order and probe unreadable or ambiguous folders', async (context) => {
  const root = tempProject(context, {
    'app/src/tsconfig.json': '{}',
    'app/jsconfig.json': '{}',
    'views/package.json': '{}',
    'views/next.config.js': 'export default {};',
    'listed/tsconfig.json': '{}',
    'docs/package.json': '{}',
  });
  const listed = new Set(['views/first.vue', 'views/second.svelte', 'listed/tsconfig.json', 'docs/readme.md']);
  const visited: string[] = [];
  const relative = (filename: string) => path.relative(root, filename).split(path.sep).join('/');
  context.mock.method(fs.promises, 'readdir', async (directory: string) => {
    const folder = relative(directory);
    // Finish the first listing last. Hashing must still start at the root.
    if (!folder) await new Promise<void>((resolve) => setImmediate(resolve));
    visited.push(folder);
    if (folder === 'app/src') throw Object.assign(new Error('cannot list'), { code: 'EACCES' });
    if (folder === 'app') return ['JSCONFIG.JSON'];
    if (folder === 'views') return ['é'];
    return fs.readdirSync(directory);
  });
  const inputs: string[] = [];
  await hashIgnoredProjectConfigs(createHash('sha256'), root, 'app/src', listed, (filename) => {
    inputs.push(relative(filename));
    return 'digest';
  });
  assert.equal(visited.at(-1), '');
  assert.deepEqual(visited.toSorted(), ['', 'app', 'app/src', 'listed', 'views']);
  assert.deepEqual(inputs, [
    'package.json',
    'app/src/tsconfig.json',
    'app/jsconfig.json',
    'views/package.json',
    'views/next.config.js',
  ]);
});

test('overlapping input snapshots bound their own listings and recheck markerless folders', async (context) => {
  const root = tempProject(context, { 'src/entry.ts': '' });
  const folders = Array.from({ length: 128 }, (_, index) => `folder-${index}`);
  const listed = new Set(['src/entry.ts', ...folders.map((folder) => `${folder}/entry.ts`)]);
  let active = 0;
  let peak = 0;
  const listings = context.mock.method(fs.promises, 'readdir', async (directory: string) => {
    active++;
    peak = Math.max(peak, active);
    await new Promise<void>((resolve) => setImmediate(resolve));
    active--;
    return directory === root || directory === path.join(root, 'src') ? fs.readdirSync(directory) : [];
  });
  async function fingerprint() {
    const hash = createHash('sha256');
    await hashIgnoredProjectConfigs(hash, root, '', listed, (filename) => fs.readFileSync(filename, 'utf8'));
    return hash.digest('hex');
  }
  const [first, second] = await Promise.all([fingerprint(), fingerprint()]);
  assert.equal(first, second);
  assert.ok(peak > 2 && peak < folders.length);
  assert.equal(listings.mock.callCount(), 2 * (listed.size + 1));
  fs.writeFileSync(path.join(root, 'src', 'jsconfig.json'), '{}');
  assert.notEqual(await fingerprint(), first);
});

test('a failed directory listing does not mask an unreadable package manifest', async (context) => {
  const root = tempProject(context);
  const denied = Object.assign(new Error('cannot read manifest'), { code: 'EACCES' });
  context.mock.method(fs.promises, 'readdir', async () => {
    throw new Error('cannot list directory');
  });
  await assert.rejects(
    hashIgnoredProjectConfigs(createHash('sha256'), root, '', new Set(), () => {
      throw denied;
    }),
    denied,
  );
});
