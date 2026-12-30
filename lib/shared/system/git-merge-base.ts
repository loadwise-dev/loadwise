import { gitOutputOrThrow } from './git.js';

const GIT_OUTPUT_LIMIT = 64 * 1024 * 1024;

function git(args: readonly string[], cwd: string) {
  return gitOutputOrThrow(cwd, args, { useCwd: true, maxBuffer: GIT_OUTPUT_LIMIT });
}

// git reports long, real paths; the caller's may be relative, linked or (on Windows) 8.3 short
// names.
function unresolvedRef(ref: string) {
  return new Error(
    `Cannot resolve git ref \`${ref}\` or its merge base with HEAD. In a shallow CI clone, fetch full history ` +
      '(`git fetch --unshallow`, or `fetch-depth: 0` in actions/checkout) and the branch you compare against.',
  );
}

// The repository top level and the merge base of `ref` and HEAD, which every --changed-since
// comparison starts from.
function mergeBaseSince(ref: string, cwd: string) {
  if (typeof ref !== 'string' || ref.length === 0 || ref.startsWith('-')) {
    throw new Error('--changed-since needs a git ref such as origin/main; refs starting with "-" are rejected.');
  }
  let top: string;
  try {
    top = git(['rev-parse', '--show-toplevel'], cwd).replace(/\r?\n$/, '');
  } catch {
    throw new Error('--changed-since needs a git repository, and git must be on PATH.');
  }
  try {
    const resolved = git(['rev-parse', '--verify', '--quiet', '--end-of-options', ref + '^{commit}'], top).trim();
    return { top, base: git(['merge-base', '--end-of-options', resolved, 'HEAD'], top).trim() };
  } catch {
    throw unresolvedRef(ref);
  }
}

export { git, mergeBaseSince };
