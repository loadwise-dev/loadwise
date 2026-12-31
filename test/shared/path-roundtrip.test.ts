import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import { parseArgs } from 'node:util';
import { optionArguments, quoteArgument } from '../../lib/shared/system/shell-argument.js';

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
