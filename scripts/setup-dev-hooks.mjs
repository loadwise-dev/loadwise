import { spawnSync } from 'node:child_process';
import { readdirSync, realpathSync } from 'node:fs';
import path from 'node:path';
import { findProgram } from '../.github/scripts/find-program.mjs';

// npm 10 can still run prepare during pack --ignore-scripts. Rebuilding here
// would overwrite dist while parallel CLI tests are importing those modules.
if (process.env.npm_config_ignore_scripts === 'true') process.exit(0);

const root = realpathSync.native(path.resolve(import.meta.dirname, '..'));

// npm's directory packer runs prepare, but skips prepack when packing a Git dependency.
// It supplies the resolved checkout directory only for that packing step.
const resolved = process.env.npm_package_resolved;
if (resolved && path.isAbsolute(resolved) && path.relative(root, resolved) === '') {
  const compiler = path.join(root, 'node_modules/typescript/bin/tsc');
  const buildTimeoutMs = 10 * 60_000;
  const build = spawnSync(process.execPath, [compiler, '-p', 'tsconfig.json'], {
    timeout: buildTimeoutMs,
    cwd: root,
    stdio: 'inherit',
    windowsHide: true,
  });
  if (build.error) throw build.error;
  process.exit(build.status ?? 1);
}

// An install without git has no hooks to set up.
const gitProgram = findProgram('git');
if (!gitProgram) process.exit(0);
const gitTimeoutMs = 60_000;
const git = (...args) =>
  spawnSync(gitProgram, args, { cwd: root, encoding: 'utf8', windowsHide: true, timeout: gitTimeoutMs });
const gitPath = (result) => realpathSync.native(result.stdout.replace(/\r?\n$/, ''));

// Changing hooksPath redirects every hook, including unrelated ones installed in .git/hooks.
function defaultHooksUnused(gitDirectory) {
  try {
    return readdirSync(path.join(gitDirectory, 'hooks')).every((name) => name.endsWith('.sample'));
  } catch (error) {
    return error.code === 'ENOENT';
  }
}

const checkout = git('rev-parse', '--show-toplevel');
if (checkout.status === 0 && gitPath(checkout) === root) {
  const directory = git('rev-parse', '--absolute-git-dir');
  const common = git('rev-parse', '--path-format=absolute', '--git-common-dir');
  if (directory.status === 0 && common.status === 0) {
    const gitDirectory = gitPath(directory);
    if (
      gitDirectory === gitPath(common) &&
      git('config', '--get', 'core.hooksPath').status === 1 &&
      defaultHooksUnused(gitDirectory)
    ) {
      git('config', '--local', 'core.hooksPath', 'hooks');
    }
  }
}
