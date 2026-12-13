import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { gitExecutable, gitHardeningArguments } from '../system/git.js';
import { realTarget } from '../system/real-target.js';
import { childEnvironment } from '../system/child-environment.js';
import type { ProjectEdit } from '../types/fix-run.js';

const patchOutputLimit = 64 * 1024 * 1024;
// Git's repository-local variables can carry a caller's repository or local configuration into the scratch diff.
const inheritedGitSettings = new Set([
  'GIT_ALTERNATE_OBJECT_DIRECTORIES',
  'GIT_COMMON_DIR',
  'GIT_CONFIG',
  'GIT_CONFIG_COUNT',
  'GIT_CONFIG_PARAMETERS',
  'GIT_DIFF_OPTS',
  'GIT_DIR',
  'GIT_GRAFT_FILE',
  'GIT_IMPLICIT_WORK_TREE',
  'GIT_INDEX_FILE',
  'GIT_NO_REPLACE_OBJECTS',
  'GIT_OBJECT_DIRECTORY',
  'GIT_PREFIX',
  'GIT_REPLACE_REF_BASE',
  'GIT_SHALLOW_FILE',
  'GIT_WORK_TREE',
]);

function stageText(root: string, name: string, text: string | undefined): void {
  if (text === undefined) return;
  const file = path.join(root, name);
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, text, { flag: 'wx' });
}

function gitPatchEnvironment(): NodeJS.ProcessEnv {
  const env = childEnvironment({ GIT_ATTR_NOSYSTEM: '1' });
  for (const name of Object.keys(env)) {
    if (inheritedGitSettings.has(name.toUpperCase())) delete env[name];
  }
  return env;
}

function renderFixPatch(updates: readonly ProjectEdit[], directory: string): Buffer {
  if (!updates.length) return Buffer.alloc(0);
  const root = realTarget(directory);
  const scratch = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-patch-'));
  const before = path.join(scratch, 'a');
  const after = path.join(scratch, 'b');
  try {
    fs.mkdirSync(before);
    fs.mkdirSync(after);
    const attributes = path.join(scratch, 'attributes');
    fs.writeFileSync(attributes, '');
    for (const update of updates) {
      const relative = path.relative(root, update.file);
      if (!relative || relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative))
        throw new Error('Cannot export a patch outside the selected project: ' + update.file);
      stageText(before, relative, update.before);
      stageText(after, relative, update.after);
    }
    // Let Git quote names and spell newline markers from the staged bytes. Even a global diff filter must not run.
    const executable = gitExecutable(scratch);
    if (executable === undefined) throw new Error('Could not generate a Git patch: git must be on PATH.');
    const generated = spawnSync(
      executable,
      [
        ...gitHardeningArguments,
        '--no-pager',
        '-c',
        'core.autocrlf=false',
        '-c',
        `core.attributesFile=${attributes}`,
        'diff',
        '--no-index',
        '--no-prefix',
        '--unified=3',
        '--binary',
        '--no-ext-diff',
        '--no-textconv',
        '--no-color',
        '--',
        'a',
        'b',
      ],
      { cwd: scratch, env: gitPatchEnvironment(), windowsHide: true, maxBuffer: patchOutputLimit },
    );
    if (generated.error) throw new Error('Could not generate a Git patch: ' + generated.error.message);
    if (generated.status !== 0 && generated.status !== 1)
      throw new Error('Could not generate a Git patch: ' + generated.stderr.toString('utf8').trim());
    return generated.stdout;
  } finally {
    fs.rmSync(scratch, { recursive: true, force: true });
  }
}

export { renderFixPatch };
