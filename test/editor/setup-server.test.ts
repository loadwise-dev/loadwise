import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import fs from 'node:fs/promises';
import path from 'node:path';
import test from 'node:test';
import { promisify } from 'node:util';
import { tempDirectory } from '../shared/temp-project.js';
import { installEditorServerFixture } from './setup-server-fixture.js';

const execute = promisify(execFile);
const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

test('stdio setup retries failed installs, atomically shares a version, and writes only launch JSON', async (context) => {
  const scratch = tempDirectory(context, 'loadwise-stdio-setup-');
  const npmCli = path.join(scratch, 'npm-cli.js');
  const env = { ...process.env, HOME: scratch, XDG_DATA_HOME: scratch, LOCALAPPDATA: scratch, npm_execpath: npmCli };
  const setup = () => execute(process.execPath, [cli, 'editor', 'setup', '--editor', 'stdio'], { cwd: scratch, env });
  await fs.writeFile(npmCli, 'process.exitCode = 1;');
  await assert.rejects(setup);
  await fs.writeFile(
    npmCli,
    installEditorServerFixture + "fs.writeFileSync(path.join(root, 'dist/bin/go-check.js'), '');",
  );
  await assert.rejects(setup, /incomplete/);
  await fs.writeFile(npmCli, installEditorServerFixture + "console.log('npm chatter');");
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
