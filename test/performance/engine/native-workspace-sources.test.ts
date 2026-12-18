import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import type { Finding } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';
import * as nativeRuntime from '../../../lib/performance/engine/native-runtime.js';
import { reviewFirstOptInConfig } from '../../shared/show-review-first.js';

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
const [major, minor] = process.versions.node.split('.').map(Number);
let skip = major < 22 || (major === 22 && minor < 13) ? 'native requires Node 22.13+' : false;
try {
  if (!skip) nativeRuntime.executable();
} catch {
  skip = 'optional native compiler is absent';
}

function write(directory: string, files: FileMap) {
  for (const [name, contents] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(directory, name)), { recursive: true });
    fs.writeFileSync(path.join(directory, name), contents);
  }
}

test('an uninstalled sibling workspace package resolves to its source on both engines', { skip }, (context) => {
  const directory = tempDirectory(context, 'loadwise-native-workspace-');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
  write(directory, {
    'package.json': '{"private":true,"workspaces":["packages/*"]}',
    // The root config covers every package and declares no alias for the sibling, as in a
    // monorepo's jsconfig.
    'tsconfig.json': '{"compilerOptions":{"target":"ES2022","strict":true,"allowJs":true},"include":["packages"]}',
    'packages/common/package.json': '{"name":"@scope/common","main":"dist/index.js"}',
    'packages/common/src/log.ts':
      'async function send(message: string): Promise<void> {}\nexport const Log = { warn: (message: string) => send(message) };',
    'packages/app/package.json': '{"name":"@scope/app"}',
    'packages/app/src/use.ts':
      "import { Log } from '@scope/common/log';\nexport async function run() {\n  Log.warn('x');\n}",
  });
  const run = (engine: string) => {
    const result = spawnSync(process.execPath, [bin, 'rel', '-p', '.', '--engine', engine, '--json'], {
      cwd: directory,
      encoding: 'utf8',
    });
    const { engine: _engine, ...report } = JSON.parse(result.stdout);
    return report;
  };
  const javascript = run('js');
  assert.ok(javascript.findings.some((finding: Finding) => finding.ruleId === 'floating-promise'));
  assert.deepEqual(run('native'), javascript);
});

test('each project resolves uninstalled sibling names in its own workspace', async (context) => {
  const { analyzeSources } = await import('../../../lib/performance/projects.js');
  const root = tempDirectory(context, 'loadwise-separate-workspaces-');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), reviewFirstOptInConfig);
  const configs = ['sync', 'async'].map((mode) => {
    const directory = path.join(root, mode);
    write(directory, {
      'package.json': '{"private":true,"workspaces":["packages/*"]}',
      'tsconfig.json': '{"compilerOptions":{"target":"ES2022","strict":true},"include":["packages"]}',
      'packages/common/package.json': '{"name":"@scope/common"}',
      'packages/common/src/index.ts': mode === 'sync' ? 'export function send() {}' : 'export async function send() {}',
      'packages/app/package.json': '{"name":"@scope/app"}',
      'packages/app/src/use.ts': "import { send } from '@scope/common';\nexport async function run() { send(); }",
    });
    return path.join(directory, 'tsconfig.json');
  });
  const { findings } = analyzeSources({ project: configs, files: [] });
  const floating = findings.filter((finding) => finding.ruleId === 'floating-promise');
  assert.equal(floating.length, 1);
  assert.match(floating[0].file ?? '', /\/async\/packages\/app\/src\/use\.ts$/);
});

test('workspace source paths are memoized within a scan and looked up again by the next one', async (context) => {
  const { withWorkspaceSources } = await import('../../../lib/performance/engine/native-workspaces.js');
  const directory = tempDirectory(context, 'loadwise-native-workspace-memo-');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
  write(directory, {
    'package.json': '{"private":true,"workspaces":["packages/*"]}',
    'packages/app/package.json': '{"name":"@scope/app"}',
    'packages/app/src/index.ts': 'export {};',
  });
  const appDirectory = path.join(directory, 'packages', 'app');
  const aliases = () => Object.keys(withWorkspaceSources({}, appDirectory).paths ?? {});
  assert.deepEqual(aliases(), ['@scope/app', '@scope/app/*']);
  write(directory, {
    'packages/common/package.json': '{"name":"@scope/common"}',
    'packages/common/src/index.ts': 'export {};',
  });
  // Within one synchronous scan the package list is reused.
  assert.deepEqual(aliases(), ['@scope/app', '@scope/app/*']);
  await Promise.resolve();
  assert.deepEqual(aliases(), ['@scope/app', '@scope/app/*', '@scope/common', '@scope/common/*']);
});
