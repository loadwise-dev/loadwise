import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { parseArgs } from 'node:util';
import { unquoteGitPath } from '../../lib/shared/system/git-paths.js';
import { optionArguments, quoteArgument } from '../../lib/shared/system/shell-argument.js';
import { tempDirectory } from './temp-project.js';

test('malformed Git quoting preserves the input instead of silently changing filenames', () => {
  assert.equal(unquoteGitPath('"missing.ts'), '"missing.ts');
  assert.equal(unquoteGitPath('"\\😃"'), '"\\😃"');
  for (const quoted of ['"\\400.ts"', '"\\777.ts"', '"\\303.ts"', '"\\377.ts"']) {
    assert.equal(unquoteGitPath(quoted), quoted);
  }
  assert.equal(unquoteGitPath('"\\357\\277\\275.ts"'), '\uFFFD.ts');
});

test('Git C-quoted paths round-trip Unicode bytes and literal astral characters', (context) => {
  const directory = tempDirectory(context, 'loadwise-git-path-');
  const names = ['café.ts', 'launch 🚀.ts'];
  if (process.platform !== 'win32') names.push('quoted "name" 🚀.ts');
  for (const name of names) fs.writeFileSync(path.join(directory, name), '');
  const git = (...args: string[]) => spawnSync('git', args, { cwd: directory, encoding: 'utf8', windowsHide: true });
  assert.equal(git('init', '-q').status, 0);
  for (const quotePath of ['true', 'false']) {
    const result = git('-c', `core.quotepath=${quotePath}`, 'ls-files', '--others');
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.stdout.trim().split(/\r?\n/).map(unquoteGitPath).sort(), names.sort());
    if (quotePath === 'true') assert.match(result.stdout, /\\[0-7]{3}/);
  }
  assert.equal(unquoteGitPath(String.raw`"an escaped \"name\" and 🚀.ts"`), 'an escaped "name" and 🚀.ts');
});

test('copyable command arguments round-trip through the native shell', () => {
  const values = ['Arabic عربي and 🚀', "Ada’s 'quoted' path", '--config=--leading-dash'];
  values.push('C:\\Work Projects\\shop api', './work projects/shop api', '--workspace', 'my apps');
  const args = values.map(quoteArgument).join(' ');
  if (process.platform === 'win32') {
    const command = `[Console]::OutputEncoding = [Text.Encoding]::UTF8
function Write-Values { ConvertTo-Json -InputObject @($args) -Compress }
Write-Values ${args}`;
    const encoded = Buffer.from(command, 'utf16le').toString('base64');
    const result = spawnSync('powershell.exe', ['-NoProfile', '-NonInteractive', '-EncodedCommand', encoded], {
      encoding: 'utf8',
      windowsHide: true,
    });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(JSON.parse(result.stdout), values);
  } else {
    const result = spawnSync('/bin/sh', ['-c', `set -- ${args}\nprintf '%s\\000' "$@"`], { encoding: 'utf8' });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.stdout.split('\0').slice(0, -1), values);
  }
  const argsForLeadingDash = optionArguments('--config', '--leading-dash');
  assert.deepEqual(argsForLeadingDash, [values[2]]);
  assert.equal(
    parseArgs({ args: argsForLeadingDash, options: { config: { type: 'string' } } }).values.config,
    '--leading-dash',
  );
});
