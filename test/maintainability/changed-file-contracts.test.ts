import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const scopes = [['--staged'], ['--changed-since', 'HEAD']];

function fixture(context: TestContext, sources: Record<string, string>) {
  const root = tempDirectory(context, 'loadwise-changed-contracts-');
  const git = (...args: string[]) => execFileSync('git', args, { cwd: root, encoding: 'utf8' });
  const write = (file: string, content: string) => {
    const destination = path.join(root, file);
    fs.mkdirSync(path.dirname(destination), { recursive: true });
    fs.writeFileSync(destination, content);
  };
  git('init', '--quiet');
  git('config', 'user.name', 'Loadwise Fixture');
  git('config', 'user.email', 'fixture@example.invalid');
  git('config', 'core.autocrlf', 'false');
  for (const [file, source] of Object.entries(sources)) write(file, source);
  git('add', '.');
  git('commit', '--quiet', '-m', 'Initial fixture');
  const report = (...args: string[]) => {
    const result = spawnSync(process.execPath, [cli, 'maint', '--json', '--fail-on=all', ...args], {
      cwd: root,
      encoding: 'utf8',
    });
    assert.ok(result.status === 0 || result.status === 1, result.stderr);
    return JSON.parse(result.stdout).findings.map(({ file, ruleId }: { file: string; ruleId: string }) => [
      file,
      ruleId,
    ]);
  };
  return { root, git, write, report };
}

test('changed scopes enforce production tsconfig strictness on the lines touched', (context) => {
  const nested = 'packages/app/tsconfig.build.json';
  const testConfig = 'packages/app/tsconfig.test.json';
  const multiline = '{\n  "compilerOptions": {\n    "strict":\n      true\n  }\n}\n';
  const unchangedProblem = '{\n  "compilerOptions": {\n    "strict": false\n  }\n}\n';
  const { git, report, write } = fixture(context, {
    'tsconfig.json': multiline,
    [testConfig]: multiline,
    [nested]: multiline,
    'packages/legacy/tsconfig.json': unchangedProblem,
    'other.json': '{}',
  });
  for (const file of ['tsconfig.json', nested, testConfig]) write(file, multiline.replace('true', 'false'));
  write('other.json', '{"compilerOptions":{"strict":false}}');
  write('packages/legacy/tsconfig.json', unchangedProblem.replace('{\n', '{\n  // unrelated edit\n'));
  git('add', '.');

  for (const args of scopes) {
    assert.deepEqual(report(...args).sort(), [
      [nested, 'tsconfig-strict-disabled'],
      ['tsconfig.json', 'tsconfig-strict-disabled'],
    ]);
  }
});

test('changed scopes keep strictness findings when Git suppresses config hunks', (context) => {
  const nested = 'packages/app/tsconfig.build.json';
  const config = '{"compilerOptions":{"strict":true}}\n';
  const { git, report, write } = fixture(context, {
    '.gitattributes': '*.json -diff\n',
    'tsconfig.json': config,
    [nested]: config,
    'other.json': config,
  });
  for (const file of ['tsconfig.json', nested, 'other.json']) write(file, config.replace('true', 'false'));
  git('add', '.');
  for (const args of scopes) {
    assert.deepEqual(report(...args).sort(), [
      [nested, 'tsconfig-strict-disabled'],
      ['tsconfig.json', 'tsconfig-strict-disabled'],
    ]);
  }
});

test('changed scopes enforce placement on rename-only destinations without inventing changed lines', (context) => {
  const allowed = 'src/routes/allowed.route.ts';
  const forbidden = 'src/other/new users.route.ts';
  const { git, report } = fixture(context, {
    'loadwise.config.json': JSON.stringify({
      maintainability: { placement: [{ suffix: '.route.ts', under: ['src/routes'] }] },
    }),
    'src/routes/users.route.ts': 'export const users = true;\n',
    'src/routes/old.route.ts': 'export const old = true;\n',
    'src/other/placeholder.js': 'export {};\n',
  });
  git('mv', 'src/routes/users.route.ts', forbidden);
  git('mv', 'src/routes/old.route.ts', allowed);
  assert.equal(git('diff', '--cached', '--name-status').match(/^R100\t/gm)?.length, 2);
  for (const args of scopes) {
    assert.deepEqual(report(...args), [[forbidden, 'file-placement']]);
  }
});
