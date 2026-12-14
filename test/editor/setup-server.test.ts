import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import fs from 'node:fs/promises';
import path from 'node:path';
import test from 'node:test';
import { promisify } from 'node:util';
import { editorServerCli, editorServerVersion } from '../../lib/editor/setup-server.js';
import { packageManifest } from '../../lib/shared/package-root.js';
import { tempDirectory } from '../shared/temp-project.js';

const execute = promisify(execFile);
const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

test('registered server recognition follows platform path casing without accepting a sibling CLI', () => {
  const server = editorServerCli();
  const alternate = server.replace('node_modules', 'NODE_MODULES');
  assert.equal(editorServerVersion(server), packageManifest.version);
  assert.equal(editorServerVersion(alternate), process.platform === 'win32' ? packageManifest.version : null);
  if (process.platform === 'win32') assert.equal(editorServerVersion(server.toLowerCase()), packageManifest.version);
  assert.equal(editorServerVersion(server + '.old'), null);
});

test('stdio setup retries failed installs, atomically shares a version, and writes only launch JSON', async (context) => {
  const scratch = tempDirectory(context, 'loadwise-stdio-setup-');
  const npmCli = path.join(scratch, 'npm-cli.js');
  const env = { ...process.env, HOME: scratch, XDG_DATA_HOME: scratch, LOCALAPPDATA: scratch, npm_execpath: npmCli };
  const setup = () => execute(process.execPath, [cli, 'editor', 'setup', '--editor', 'stdio'], { cwd: scratch, env });
  await fs.writeFile(npmCli, 'process.exitCode = 1;');
  await assert.rejects(setup);
  await fs.writeFile(
    npmCli,
    `
    const fs = require('node:fs');
    const path = require('node:path');
    const stage = process.argv[process.argv.indexOf('--prefix') + 1];
    const bin = path.join(stage, 'node_modules', 'loadwise', 'dist', 'bin');
    fs.mkdirSync(bin, {recursive: true});
    fs.writeFileSync(path.join(bin, 'loadwise.js'), 'ready');
    console.log('npm chatter');
  `,
  );
  const [first, second] = await Promise.all([setup(), setup()]);
  assert.equal(first.stdout, second.stdout);
  const settings = JSON.parse(first.stdout);
  assert.equal(settings.command, process.execPath);
  assert.deepEqual(settings.args.slice(1), ['lsp', '--stdio']);
  assert.ok(path.isAbsolute(settings.args[0]));
  assert.equal(await fs.readFile(settings.args[0], 'utf8'), 'ready');
  await fs.writeFile(npmCli, 'process.exitCode = 1;');
  assert.equal((await setup()).stdout, first.stdout);
});
