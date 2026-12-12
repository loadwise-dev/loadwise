import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { hasFrontendSourcesInWorkspaces } from '../../lib/accessibility/frontend-detect.js';
import { listFiles, someProjectFile } from '../../lib/shared/system/project-files.js';
import { runPillars, selectPillars } from '../../lib/shared/reporting/pillars.js';
import { tempProject } from '../shared/temp-project.js';

test('a frontend probe stops at the first visible candidate without shortening a full inventory', (context) => {
  const root = tempProject(context, {
    'a/view.tsx': 'export {};',
    'z/server.ts': 'export {};',
  });
  execFileSync('git', ['init', '-q'], { cwd: root });
  const stats = context.mock.method(fs, 'lstatSync');
  assert.equal(hasFrontendSourcesInWorkspaces(root, []), true);
  assert.equal(
    stats.mock.calls.some(({ arguments: [name] }) => name === path.join(root, 'z', 'server.ts')),
    false,
  );
  assert.deepEqual(listFiles(root), ['a/view.tsx', 'package.json', 'z/server.ts']);
});

test('each check sees template and manifest changes while respecting ignored and generated sources', (context) => {
  const root = tempProject(context, {
    '.gitignore': 'hidden/\n',
    'hidden/blocked.jsx': '',
    'site/index.html': '',
    'sub/coverage/index.html': '',
    'build/index.html': '',
    'src/main.ts': '',
  });
  execFileSync('git', ['init', '-q'], { cwd: root });
  const probe = () => hasFrontendSourcesInWorkspaces(root, []);
  assert.equal(probe(), false);
  const file = path.join(root, 'src', 'page.html.j2');
  fs.writeFileSync(file, '<img>');
  assert.equal(probe(), true);
  fs.unlinkSync(file);
  assert.equal(probe(), false);
  fs.writeFileSync(path.join(root, 'package.json'), '{"devDependencies":{"astro":"*"}}');
  assert.equal(probe(), true);
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  assert.equal(probe(), false);
});

test('workspace probes visit only selected packages and propagate an early match from a nested folder', (context) => {
  const root = tempProject(context, {
    'package.json': '{"workspaces":["packages/*"]}',
    'packages/app/package.json': '{"name":"app"}',
    'packages/app/src/app.astro': '',
    'packages/api/package.json': '{"name":"api"}',
    'packages/api/index.ts': '',
    'packages/api/tsconfig.json': '{}',
    'packages/app/tsconfig.json': '{}',
  });
  assert.equal(hasFrontendSourcesInWorkspaces(root, ['api']), false);
  assert.equal(hasFrontendSourcesInWorkspaces(root, ['app']), true);
  assert.equal(hasFrontendSourcesInWorkspaces(root, ['unknown']), true);
  const visited: string[] = [];
  assert.equal(
    someProjectFile(
      root,
      (file) => {
        visited.push(file);
        return file.endsWith('.astro');
      },
      () => false,
    ),
    true,
  );
  assert.equal(visited.at(-1), 'packages/app/src/app.astro');
});

test('a combined backend check probes once and retains the inapplicable checker in report order', async (context) => {
  const directory = tempProject(context, { 'index.ts': 'export {};' });
  const selected = selectPillars({ only: 'perf,a11y' }).map((pillar) =>
    pillar.name === 'perf' ? { ...pillar, run: async () => ({ code: 0, stdout: '{}', stderr: '' }) } : pillar,
  );
  const reads = context.mock.method(fs, 'readFileSync');
  const runs = await runPillars(selected, () => ({ directory, flags: [], workspaces: [], relative: (p) => p }));
  assert.equal(runs[0]?.stdout, '{}');
  assert.equal(runs[1]?.notApplicable, 'no-frontend-sources');
  assert.equal(
    reads.mock.calls.filter(({ arguments: [name] }) => name === path.join(directory, 'package.json')).length,
    1,
  );
});
