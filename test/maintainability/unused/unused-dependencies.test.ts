import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempProject } from '../../shared/temp-project.js';
import { parseReport } from '../../types/cli-report.js';
import type { CleanupContext, ProjectFiles } from '../../shared/temp-project.js';

const cli = path.join(import.meta.dirname, '../../../bin/loadwise.js');

function project(context: CleanupContext, dependency: string, sources: ProjectFiles) {
  return tempProject(context, {
    'package.json': JSON.stringify({ private: true, dependencies: { [dependency]: '*' } }),
    'src/index.ts': 'export const value = 1;\n',
    ...sources,
  });
}

function unusedDependencies(root: string) {
  const result = spawnSync(process.execPath, [cli, 'maint', root, '--json'], { encoding: 'utf8', windowsHide: true });
  return parseReport(result.stdout).findings.filter(({ ruleId }) => ruleId === 'unused-dependency');
}

test('a linked consumer withholds unused dependency findings', (context) => {
  const manifest = { 'node_modules/formatter/package.json': '{"name":"formatter"}' };
  const root = project(context, 'formatter', manifest);
  assert.equal(unusedDependencies(root).length, 1);
  const external = tempProject(context, { 'index.js': 'require("formatter");' });
  fs.symlinkSync(external, path.join(root, 'linked-consumer'), 'junction');
  assert.deepEqual(unusedDependencies(root), []);
});

test('project-local pnpm virtual-store manifests count as installed', (context) => {
  const store = 'node_modules/.pnpm/pnpm-fixture@1/node_modules/pnpm-fixture';
  const root = project(context, 'pnpm-fixture', { [store + '/package.json']: '{"name":"pnpm-fixture"}' });
  fs.symlinkSync(path.join(root, store), path.join(root, 'node_modules', 'pnpm-fixture'), 'junction');
  const [finding] = unusedDependencies(root);
  assert.match(finding?.message ?? '', /"pnpm-fixture"/);
});
