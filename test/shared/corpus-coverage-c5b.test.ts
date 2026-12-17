// The security checker alone on a folder that has no config of its own but sits inside a package
// whose config covers it, as perf and the combined check already do.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';
import type { Finding } from '../../lib/shared/types.js';
import type { TestContext } from 'node:test';
import type { FileMap } from '../types/project-files.js';
import { tempProject } from './temp-project.js';
import { withReviewFirstOptIn } from './show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const insecureSource = "process.env.NODE_TLS_REJECT_UNAUTHORIZED = '0';\nexport {};\n";

function project(context: TestContext, files: FileMap) {
  return optedInProject(context, files, { isolate: false, prefix: 'loadwise-c5b-' });
}

function loadwise(cwd: string, ...args: string[]) {
  const run = spawnSync(process.execPath, [cli, ...args], {
    cwd,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, LOADWISE_AGENT: '0' },
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

const packageFiles = {
  'package.json': '{"name":"server"}',
  'tsconfig.json': JSON.stringify({ include: ['src/**/*.ts'] }),
  'src/api/connection.ts': insecureSource,
  'src/other/connection.ts': insecureSource,
};

test('check --only sec and sec on a covered folder scan its sources and only them', (context) => {
  const root = project(context, packageFiles);
  const folder = path.join(root, 'src/api');
  const checked = loadwise(folder, 'check', '--json', '--only', 'sec');
  assert.equal(checked.code, 1, checked.stderr);
  assert.doesNotMatch(checked.stderr, /no tsconfig\.json or jsconfig\.json/);
  const security = JSON.parse(checked.stdout).security;
  assert.equal(security.scannedFiles, 1);
  assert.deepEqual([...new Set(security.findings.map(({ file }: Finding) => file))], ['connection.ts']);
  const direct = loadwise(folder, 'sec', '--json');
  assert.equal(direct.code, 1, direct.stderr);
  assert.equal(JSON.parse(direct.stdout).scannedFiles, 1);
});

test('check --only sec on a folder no config covers keeps the skipped-checker note', (context) => {
  const root = project(context, { ...packageFiles, 'scripts/connection.ts': insecureSource });
  const run = loadwise(path.join(root, 'scripts'), 'check', '--json', '--only', 'sec');
  assert.equal(run.code, 0, run.stderr);
  assert.match(run.stderr, /no tsconfig\.json or jsconfig\.json in .*scripts; skipped the security checker/);
  assert.equal(JSON.parse(run.stdout).security, null);
});
