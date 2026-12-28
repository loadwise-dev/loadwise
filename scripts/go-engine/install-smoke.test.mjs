import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import {
  astGrepStaysZipped,
  cases,
  errorProblems,
  missingEngineProblems,
  packument,
  parseArguments,
  run,
} from './install-smoke.mjs';

const repositoryRoot = path.resolve(import.meta.dirname, '..', '..');
const target = `${process.platform}-${process.arch}`;

test('the packument points at the tarball with the hashes npm checks', () => {
  const tarball = Buffer.from('packed');
  const manifest = { name: 'loadwise', version: '1.2.3', optionalDependencies: { '@loadwise/engine-x-y': '1.2.3' } };
  const document = packument(manifest, tarball, 'http://127.0.0.1:1/loadwise.tgz');

  assert.equal(document['dist-tags'].latest, '1.2.3');
  const published = document.versions['1.2.3'];
  assert.deepEqual(published.optionalDependencies, manifest.optionalDependencies);
  assert.equal(published.dist.integrity, 'sha512-' + createHash('sha512').update(tarball).digest('base64'));
  assert.ok(Date.parse(document.time['1.2.3']) < Date.parse('2021-01-01'));
});

test('arguments select the tarballs, managers and cases', () => {
  const options = parseArguments(['--tarballs', 'packed', '--managers', 'npm,bun', '--cases', 'bun', '--keep']);
  assert.equal(options.tarballs, path.resolve('packed'));
  assert.deepEqual(options.managers, ['npm', 'bun']);
  assert.deepEqual(options.cases, ['bun']);
  assert.equal(options.keep, true);
  assert.throws(() => parseArguments([]), /--tarballs/);
  assert.throws(() => parseArguments(['--tarballs', 'x', '--managers', 'yarn']), /Unknown manager/);
  assert.throws(() => parseArguments(['--tarballs', 'x', '--cases', 'nope']), /Unknown case/);
});

test('case names are unique', () => {
  assert.equal(new Set(cases.map(({ name }) => name)).size, cases.length);
});

test('a missing engine must name the package and the flag of the manager in use', () => {
  const output = `Loadwise needs the Go engine binary for ${target}. @loadwise/engine-${target} (pnpm: --no-optional)`;
  assert.deepEqual(missingEngineProblems({ status: 2, output }, 'pnpm'), []);
  assert.deepEqual(missingEngineProblems({ status: 2, output }, 'yarn-classic'), [
    'the output lacks "--ignore-optional"',
  ]);
});

test('an install error with another exit code or a stack trace fails', () => {
  const output = 'Error: broken\n    at main (file:///x/loadwise.js:1:2)\n';
  assert.deepEqual(errorProblems({ status: 1, output }, ['broken']), [
    'exit code 1, expected 2',
    'the output has a stack trace',
  ]);
  assert.deepEqual(errorProblems({ status: 2, output: 'Look at line 1:2\r\n    at the end\r\n' }, []), []);
});

test(
  'a Windows manager found on PATH can load its sibling launcher',
  { skip: process.platform !== 'win32' },
  async (context) => {
    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), 'manager path '));
    context.after(() => fs.rmSync(cwd, { recursive: true, force: true }));
    const bin = path.join(cwd, 'bin');
    fs.mkdirSync(bin);
    fs.writeFileSync(path.join(bin, 'npm.cmd'), '@type "%~dp0version.txt"\r\n');
    fs.writeFileSync(path.join(bin, 'version.txt'), '11.0.0');
    const env = { ...process.env };
    const pathKey = Object.keys(env).find((key) => key.toLowerCase() === 'path');
    env[pathKey] = bin;
    const { status, stdout, stderr } = await run(['npm', '--version'], { cwd, env });
    assert.equal(status, 0, stderr);
    assert.equal(stdout.trim(), '11.0.0');
  },
);

test('the smoke command preserves literal path arguments', async (context) => {
  const cwd = fs.mkdtempSync(path.join(os.tmpdir(), 'manager path '));
  context.after(() => fs.rmSync(cwd, { recursive: true, force: true }));
  fs.writeFileSync(path.join(cwd, 'args.cjs'), 'console.log(JSON.stringify(process.argv.slice(2)))');
  const env = { ...process.env, PART: 'replacement' };
  const args = ['--omit=optional', 'a b/café (x)', '100%PART%', '$PART', 'a`b'];
  const commands = [[process.execPath, 'args.cjs']];
  if (process.platform === 'win32') {
    const shim = path.join(cwd, 'manager.cmd');
    fs.writeFileSync(shim, `@"${process.execPath}" args.cjs %*\r\n`);
    commands.push([shim]);
  }
  for (const command of commands) {
    const { status, stdout, stderr } = await run([...command, ...args], { cwd, env });
    assert.equal(status, 0, stderr);
    assert.deepEqual(JSON.parse(stdout), args);
  }
});

// Only Node 22 fails here with spawn's own `timeout` option, so the Alpine jobs run this file too.
test('looking for a missing program does not keep the process waiting', () => {
  const script = `import { run } from ${JSON.stringify(new URL('install-smoke.mjs', import.meta.url).href)};
    // The .exe name makes Windows start it directly too, without a shell.
    const { status } = await run(['loadwise-no-such-program.exe'], { cwd: process.cwd(), env: process.env });
    console.log(status);`;
  const { status, signal, stdout, stderr } = spawnSync(process.execPath, ['--input-type=module', '--eval', script], {
    encoding: 'utf8',
    timeout: 20_000,
  });
  assert.equal(signal, null, 'the process was still waiting after 20 seconds');
  assert.equal(status, 0, stderr);
  assert.equal(stdout.trim(), 'null');
});

// Yarn's Plug'n'Play keeps a package inside its zip unless the package asks otherwise, and the Go engine, a native
// program, reads polyglot rules and schemas from loadwise's own folder.
test('loadwise asks Yarn to unpack it, because the native engine reads its files', () => {
  const manifest = JSON.parse(fs.readFileSync(path.join(repositoryRoot, 'package.json'), 'utf8'));
  assert.equal(manifest.preferUnplugged, true);
});

test("only Plug'n'Play outside Windows keeps the ast-grep binary inside a zip archive", () => {
  const pnp = cases.find(({ name }) => name === 'yarn-berry-pnp');
  assert.equal(astGrepStaysZipped(pnp, 'linux'), true);
  assert.equal(astGrepStaysZipped(pnp, 'darwin'), true);
  assert.equal(astGrepStaysZipped(pnp, 'win32'), false);
  assert.equal(
    astGrepStaysZipped(
      cases.find(({ name }) => name === 'yarn-berry-node-modules'),
      'linux',
    ),
    false,
  );
});
