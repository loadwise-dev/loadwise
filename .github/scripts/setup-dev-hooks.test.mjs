import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

const repositoryRoot = fileURLToPath(new URL('../../', import.meta.url));
const setupScript = 'scripts/setup-dev-hooks.mjs';
const source = path.join(repositoryRoot, setupScript);

// The script imports it, so a copy of the script needs it at the same relative place.
function copyHelper(checkout) {
  const helper = path.join(checkout, '.github', 'scripts', 'find-program.mjs');
  fs.mkdirSync(path.dirname(helper), { recursive: true });
  fs.copyFileSync(new URL('./find-program.mjs', import.meta.url), helper);
}

test('npm Git dependency preparation builds only the resolved checkout and propagates compiler failures', (context) => {
  const directory = fs.mkdtempSync(path.join(fs.realpathSync.native(os.tmpdir()), 'loadwise-git-prepare-'));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const script = path.join(directory, setupScript);
  const compiler = path.join(directory, 'node_modules/typescript/bin/tsc');
  fs.mkdirSync(path.dirname(script), { recursive: true });
  fs.mkdirSync(path.dirname(compiler), { recursive: true });
  fs.copyFileSync(source, script);
  copyHelper(directory);
  fs.writeFileSync(compiler, 'console.log(process.argv.slice(2).join(" ")); process.exit(3);');
  const run = (resolved, ignoreScripts = 'false') =>
    spawnSync(process.execPath, [script], {
      env: { ...process.env, npm_package_resolved: resolved, npm_config_ignore_scripts: ignoreScripts },
      encoding: 'utf8',
    });
  assert.equal(run(path.dirname(directory)).status, 0);
  const ignored = run(directory, 'true');
  assert.equal(ignored.status, 0, ignored.stderr);
  assert.equal(ignored.stdout, '');
  const packed = run(directory);
  assert.equal(packed.status, 3, packed.stderr);
  assert.equal(packed.stdout.trim(), '-p tsconfig.json');
});

test('dependency setup respects local and inherited hooks, clean clones, and non-repository installs', (context) => {
  const temporary = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-dev-hooks-'));
  context.after(() => fs.rmSync(temporary, { recursive: true, force: true }));
  const env = { ...process.env, GIT_CONFIG_GLOBAL: path.join(temporary, 'global-config'), GIT_CONFIG_NOSYSTEM: '1' };
  function fixture(name) {
    const cwd = path.join(temporary, name);
    const scripts = path.join(cwd, 'scripts');
    fs.mkdirSync(scripts, { recursive: true });
    const script = path.join(scripts, 'setup-dev-hooks.mjs');
    fs.copyFileSync(source, script);
    copyHelper(cwd);
    return {
      git: (...args) => spawnSync('git', args, { cwd, env, encoding: 'utf8', windowsHide: true }),
      run() {
        const result = spawnSync(process.execPath, [script], { cwd, env, encoding: 'utf8' });
        assert.equal(result.status, 0, result.stderr);
      },
    };
  }

  fixture('staged-runtime').run();

  const occupied = fixture('occupied');
  assert.equal(occupied.git('init', '-q').status, 0);
  const hook = path.join(temporary, 'occupied', '.git', 'hooks', 'post-merge');
  fs.mkdirSync(path.dirname(hook), { recursive: true });
  fs.writeFileSync(hook, '#!/bin/sh\necho custom\n', { mode: 0o755 });
  occupied.run();
  assert.equal(occupied.git('config', '--get', 'core.hooksPath').status, 1);
  assert.equal(fs.readFileSync(hook, 'utf8'), '#!/bin/sh\necho custom\n');

  const clean = fixture('clean');
  assert.equal(clean.git('init', '-q').status, 0);
  clean.run();
  assert.equal(clean.git('config', '--local', '--get', 'core.hooksPath').stdout.trim(), 'hooks');
  assert.equal(clean.git('config', '--local', 'core.hooksPath', 'my-hooks').status, 0);
  clean.run();
  assert.equal(clean.git('config', '--local', '--get', 'core.hooksPath').stdout.trim(), 'my-hooks');

  const inherited = fixture('inherited');
  assert.equal(inherited.git('init', '-q').status, 0);
  assert.equal(inherited.git('config', '--global', 'core.hooksPath', 'global-hooks').status, 0);
  inherited.run();
  assert.equal(inherited.git('config', '--local', '--get', 'core.hooksPath').status, 1);
  assert.equal(inherited.git('config', '--get', 'core.hooksPath').stdout.trim(), 'global-hooks');

  const linkedWorktree = clean.git('worktree', 'add', '--orphan', '-b', 'linked', path.join(temporary, 'linked'));
  assert.equal(linkedWorktree.status, 0, linkedWorktree.stderr);
  const linked = fixture('linked');
  assert.equal(clean.git('config', '--global', '--unset', 'core.hooksPath').status, 0);
  assert.equal(clean.git('config', '--local', '--unset', 'core.hooksPath').status, 0);
  linked.run();
  assert.equal(clean.git('config', '--local', '--get', 'core.hooksPath').status, 1);
});

test('the staged Action leaves out the dev hook setup, since its install runs no lifecycle scripts', (context) => {
  const temporary = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-staged-hooks-'));
  context.after(() => fs.rmSync(temporary, { recursive: true, force: true }));
  const source = path.join(temporary, 'checkout');
  const stageScript = 'scripts/stage-action.ts';
  fs.mkdirSync(path.join(source, 'scripts'), { recursive: true });
  for (const file of ['package.json', 'package-lock.json', stageScript, setupScript]) {
    fs.copyFileSync(path.join(repositoryRoot, file), path.join(source, file));
  }

  for (const prebuilt of [false, true]) {
    if (prebuilt) {
      const bin = path.join(source, 'dist', 'bin');
      fs.mkdirSync(bin, { recursive: true });
      fs.writeFileSync(path.join(bin, 'github-action.js'), '');
    }
    const stage = spawnSync(process.execPath, ['--experimental-strip-types', path.join(source, stageScript)], {
      env: { ...process.env, RUNNER_TEMP: temporary },
      encoding: 'utf8',
    });
    assert.equal(stage.status, 0, stage.stderr);
    const runtime = stage.stdout.trim();
    assert.ok(fs.existsSync(path.join(runtime, 'package.json')));
    assert.equal(fs.existsSync(path.join(runtime, setupScript)), false);
  }
});
