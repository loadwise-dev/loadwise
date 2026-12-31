import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import type { Finding } from '../../../lib/shared/types.js';
import { withReviewFirstOptIn } from '../show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');

function tempProject(context: { after(cleanup: () => void): void }, files: Readonly<Record<string, string>>): string {
  const base = process.env.LOCALAPPDATA ? path.join(process.env.LOCALAPPDATA, 'Temp', 'AI-Work') : os.tmpdir();
  fs.mkdirSync(base, { recursive: true });
  const root = fs.mkdtempSync(path.join(base, 'loadwise-convergence-test-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }));
  // Fixtures opt in to the rules hidden by default, so these tests still see their findings.
  for (const [name, content] of Object.entries(
    withReviewFirstOptIn({ 'package.json': '{ "private": true }\n', ...files }),
  )) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), content);
  }
  return root;
}

test('fix --all applies a path-traversal fix inside an async Express handler it also wraps', (context) => {
  const root = tempProject(context, {
    'package.json': JSON.stringify({ name: 'probe', private: true, type: 'module', dependencies: { express: '4' } }),
    'tsconfig.json': JSON.stringify({
      compilerOptions: { target: 'es2022', module: 'nodenext', moduleResolution: 'nodenext', noEmit: true },
      include: ['src'],
    }),
    'node_modules/express/package.json': JSON.stringify({ name: 'express', version: '0.0.0', types: 'index.d.ts' }),
    // Express contextually types the callback, including the next parameter added by the fix.
    'node_modules/express/index.d.ts': [
      'interface Request { params: { name: string } }',
      'interface Response { send(text: string): void }',
      'type Handler = (req: Request, res: Response, next: (error: unknown) => void) => void;',
      'declare function express(): { get(path: string, handler: Handler): void };',
      'export = express;',
    ].join('\n'),
    'src/promises.ts': [
      "import { readFile } from 'node:fs/promises';",
      "import path from 'node:path';",
      "import express from 'express';",
      'const app = express();',
      "app.get('/x', async (req, res) => {",
      "  await readFile(path.resolve('/data', req.params.name));",
      "  res.send('ok');",
      '});',
      '',
    ].join('\n'),
    'src/other.ts':
      "import { join } from 'node:path';\nimport { readFileSync } from 'node:fs';\nexport const x = readFileSync;\n",
  });
  const fix = (): ReturnType<typeof spawnSync> =>
    spawnSync(process.execPath, [bin, 'fix', '--all', '--json', '--no-format'], {
      cwd: root,
      encoding: 'utf8',
      timeout: 120_000,
      env: { ...process.env, NO_COLOR: '1' },
    });
  const first = fix();
  assert.equal(first.status, 0, String(first.stderr));
  const report = JSON.parse(String(first.stdout));
  const applied = new Set(report.applied.map((finding: Finding) => finding.ruleId));
  for (const ruleId of ['async-route-unhandled-rejection', 'path-traversal', 'unused-import'])
    assert.ok(applied.has(ruleId), ruleId);
  assert.deepEqual(report.notApplied, []);
  const handlerText = fs.readFileSync(path.join(root, 'src/promises.ts'), 'utf8');
  assert.match(handlerText, /^ {2}try \{$/m);
  assert.ok(
    handlerText.includes(
      "    await readFile(path.resolve('/data', path.basename(req.params.name).replace(/^\\.{0,2}$/, () => { throw new Error('Invalid path segment'); })));",
    ),
  );
  assert.doesNotMatch(fs.readFileSync(path.join(root, 'src/other.ts'), 'utf8'), /join/);

  const second = fix();
  assert.equal(second.status, 0, String(second.stderr));
  const rerun = JSON.parse(String(second.stdout));
  assert.equal(rerun.changedFiles, 0);
  assert.equal(fs.readFileSync(path.join(root, 'src/promises.ts'), 'utf8'), handlerText);
});
