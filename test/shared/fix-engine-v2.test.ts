import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import { tempProject } from './temp-project.js';
import { withReviewFirstOptIn } from './show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

function fixture(context: test.TestContext, files: Record<string, string>) {
  return optedInProject(context, files, { isolate: false, prefix: 'loadwise-fix-v2-' });
}

test('reviewing two compression fixes adds promisify once and keeps the inline type import', (context) => {
  const root = fixture(context, {
    'package.json': '{"private":true}',
    'tsconfig.json':
      '{"compilerOptions":{"target":"ES2022","module":"ESNext","moduleResolution":"Bundler","strict":true,"verbatimModuleSyntax":true}}',
    'types.d.ts': `declare module 'util' {
  export interface InspectOptions { depth?: number }
  export function format(value: unknown): string;
  export function promisify(fn: unknown): (value: string) => Promise<string>;
}
declare module 'zlib' {
  const zlib: { gzipSync(input: string): string; gzip(input: string, done: () => void): void };
  export default zlib;
}`,
    'pack.ts': `import zlib from 'zlib';
import { type InspectOptions, format } from 'util';
export async function packOne(buffer: string, options: InspectOptions) {
  format(options);
  return zlib.gzipSync(buffer);
}
export async function packTwo(buffer: string) {
  return zlib.gzipSync(buffer);
}
`,
  });
  const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const run = (args: string[]) =>
    JSON.parse(
      execFileSync(process.execPath, [cli, 'fix', '--only', 'perf', ...args, '--json'], {
        cwd: root,
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
      }),
    );
  const readSource = () => fs.readFileSync(path.join(root, 'pack.ts'), 'utf8');
  const before = readSource();
  const preview = run([]);
  assert.deepEqual(preview.applied, []);
  assert.equal(preview.pendingReview.length, 2);
  const ids = preview.pendingReview.map(({ id, ruleId, fix }: Finding) => {
    assert.equal(ruleId, 'node-sync-compression-in-async');
    assert.equal(fix?.safety, 'unsafe');
    assert.ok(id);
    return id;
  });
  assert.equal(readSource(), before);
  assert.deepEqual(run(['--apply']).applied, []);
  assert.equal(readSource(), before);
  const selected = run(['--id', ids.join(',')]);
  assert.deepEqual(selected.applied.map(({ id }: Finding) => id).sort(), ids.sort());
  assert.deepEqual(selected.pendingReview, []);
  const updated = readSource();
  assert.match(updated, /^import \{ type InspectOptions, format, promisify \} from 'util';$/m);
  assert.equal(updated.match(/promisify\(zlib\.gzip\)/g)?.length, 2);
});
