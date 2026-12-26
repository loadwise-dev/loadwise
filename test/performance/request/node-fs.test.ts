import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { Finding } from '../../../lib/shared/types.js';
import { reviewFirstOptInConfig } from '../../shared/show-review-first.js';
import { tempDirectory } from '../../shared/temp-project.js';

const projectHandler = [
  "import { readFileSync } from 'node:fs';",
  'export async function handle() {',
  "  await fetch('https://a.test/x');",
  "  return readFileSync('logo.png');",
  '}',
].join('\n');

function scanProject(directory: string, file: string, content = projectHandler) {
  fs.mkdirSync(path.dirname(path.join(directory, file)), { recursive: true });
  fs.writeFileSync(path.join(directory, 'package.json'), '{"private":true}');
  fs.writeFileSync(
    path.join(directory, 'tsconfig.json'),
    JSON.stringify({
      compilerOptions: { target: 'ES2022', module: 'NodeNext', types: [] },
      include: ['src', 'scripts'],
    }),
  );
  fs.writeFileSync(path.join(directory, file), content);
  // The rules are hidden by default; the test is about how their path context is classified.
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
  const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
  return ['perf', 'rel'].flatMap((checker) => {
    const run = spawnSync(process.execPath, [bin, checker, file, '--json', '--include-contextual'], {
      cwd: directory,
      encoding: 'utf8',
      timeout: 120000,
    });
    return JSON.parse(run.stdout).findings;
  });
}

test('a project that itself sits under a folder named scripts or tools keeps request-path findings at default level', (context) => {
  const root = tempDirectory(context, 'loadwise-root-path-');
  const request = scanProject(path.join(root, 'scripts', 'tools', 'app'), 'src/handler.ts');
  assert.deepEqual(request.map((finding: Finding) => finding.ruleId).sort(), [
    'http-call-without-timeout',
    'node-sync-fs-in-async',
  ]);
  assert.deepEqual(
    request.map((finding: Finding) => finding.contextualReason),
    request.map(() => undefined),
  );
  const script = scanProject(path.join(root, 'app'), 'scripts/job.ts');
  assert.ok(script.length > 0 && script.every((finding: Finding) => finding.contextualReason));
});

test('a project nested under a test folder of a larger git repository keeps request-path findings at default level', (context) => {
  const root = tempDirectory(context, 'loadwise-nested-repo-');
  fs.mkdirSync(path.join(root, '.git'));
  const request = scanProject(path.join(root, 'test', 'app'), 'src/handler.ts');
  assert.equal(request.length, 2);
  assert.ok(request.every((finding: Finding) => finding.contextualReason === undefined));
});

test('sequential sync process calls in a one-off CLI build script stay contextual even inside a loop', (context) => {
  const root = tempDirectory(context, 'loadwise-cli-loop-');
  const source = [
    "import { execSync } from 'node:child_process';",
    'async function main() {',
    "  for (const target of ['a', 'b']) execSync(`pnpm build ${target}`);",
    '}',
    'void main();',
  ].join('\n');
  const findings = scanProject(path.join(root, 'app'), 'scripts/build.ts', source).filter(
    (finding: Finding) => finding.ruleId === 'node-sync-process-in-async',
  );
  assert.ok(findings.length > 0 && findings.every((finding: Finding) => finding.contextualReason));
});
