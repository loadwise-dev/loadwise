import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { lint } from '../helpers.js';
import { tempDirectory } from '../../shared/temp-project.js';
import { cliEntryPath } from '../../../lib/shared/package-root.js';
import type { Finding } from '../../../lib/shared/types.js';

const membershipSource = [
  'export function pick(ids: string[], allowed: string[]) {',
  '  return ids.filter((id) => allowed.includes(id));',
  '}',
].join('\n');

const locationsOf = (findings: readonly Finding[]) =>
  findings.filter(({ ruleId }) => ruleId === 'array-repeated-membership').map(({ line, column }) => [line, column]);

test('a line or paragraph separator in a comment does not move the lines of later findings', () => {
  const expected = locationsOf(lint('/* note here */\n' + membershipSource));
  assert.deepEqual(expected, [[3, 37]]);
  for (const separator of ['\u2028', '\u2029', '\r']) {
    assert.deepEqual(
      locationsOf(lint(`/* note${separator}here */\n` + membershipSource)),
      expected,
      JSON.stringify(separator),
    );
  }
});

test('a project checked out below a vendor folder is analysed, while its own vendor folder stays skipped', (context) => {
  const project = path.join(tempDirectory(context, 'loadwise-vendor-'), 'vendor', 'acme');
  const write = (name: string, text: string) => {
    fs.mkdirSync(path.dirname(path.join(project, name)), { recursive: true });
    fs.writeFileSync(path.join(project, name), text);
  };
  write('package.json', '{}');
  write(
    'tsconfig.json',
    JSON.stringify({ compilerOptions: { target: 'ES2022', types: [] }, include: ['src/**/*.ts', 'vendor/**/*.ts'] }),
  );
  write('src/pick.ts', membershipSource);
  write('vendor/lib.ts', membershipSource);
  const scan = spawnSync(process.execPath, [cliEntryPath, 'perf', '-p', '.', '--json', '--include-contextual'], {
    cwd: project,
    encoding: 'utf8',
    windowsHide: true,
  });
  const report: { findings: Finding[] } = JSON.parse(scan.stdout);
  const files = report.findings
    .filter(({ ruleId }) => ruleId === 'array-repeated-membership')
    .map(({ file }) => file?.replaceAll('\\', '/'));
  assert.deepEqual(files, ['src/pick.ts'], scan.stderr);
});
