import { spawn, spawnSync } from 'node:child_process';
import { createHash, randomUUID } from 'node:crypto';
import { once } from 'node:events';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { requireProgram } from '../.github/scripts/find-program.mjs';

const stagedDiff = ['diff', '--cached', '--raw', '--no-abbrev', '--no-renames', '--diff-filter=ADMT', '-z'];
const projectSettings = [
  '.editorconfig',
  '.gitattributes',
  '.gitignore',
  '.oxlintrc.json',
  '.prettierignore',
  '.prettierrc',
  '.prettierrc.json',
  'tsconfig.json',
];
const lintable = /\.(?:[cm]?[jt]s|[jt]sx)$/i;
const formattable = /\.(?:jsonc?|mdx?|ya?ml|html?|css|vue)$/i;
// The child starts directly, so Windows' native command length limit applies.
const batchLimit = 12_000;

function git(args, options) {
  const result = spawnSync(requireProgram('git'), args, { encoding: 'utf8', windowsHide: true, ...options });
  if (result.error) throw result.error;
  if (result.status !== 0) throw new Error(result.stderr.trim() || `git ${args[0]} failed`);
  return result.stdout;
}

function nullSeparated(files) {
  return files.map((file) => file + '\0').join('');
}

async function readStagedDiff(stagedModes) {
  const child = spawn(requireProgram('git'), stagedDiff, { stdio: ['ignore', 'pipe', 'inherit'], windowsHide: true });
  const closed = once(child, 'close');
  const hash = createHash('sha256');

  async function consumeOutput() {
    let remainder = Buffer.alloc(0);
    let metadata;
    for await (const chunk of child.stdout) {
      hash.update(chunk);
      if (!stagedModes) continue;

      const data = remainder.length ? Buffer.concat([remainder, chunk]) : chunk;
      let start = 0;
      for (let end = data.indexOf(0); end !== -1; end = data.indexOf(0, start)) {
        const field = data.subarray(start, end);
        start = end + 1;
        if (!metadata) {
          metadata = field;
          continue;
        }

        const [, newMode] = metadata.toString('ascii').split(' ');
        metadata = undefined;
        if (newMode !== '100644' && newMode !== '100755') continue;
        const file = field.toString('utf8');
        if (!lintable.test(file) && !formattable.test(file)) continue;
        // Formatter arguments are strings. A lossy decode could point to a different index entry.
        if (Buffer.from(file).equals(field)) stagedModes.set(file, newMode);
      }
      remainder = data.subarray(start);
    }
  }

  const [[status]] = await Promise.all([closed, consumeOutput()]);
  if (status !== 0) throw new Error('git diff failed');
  return hash.digest('hex');
}

function* fileBatches(files) {
  let batch = [];
  let length = 0;
  for (const file of files) {
    const argumentLength = file.length + 5;
    if (batch.length && length + argumentLength > batchLimit) {
      yield batch;
      batch = [];
      length = 0;
    }
    batch.push(file);
    length += argumentLength;
  }
  if (batch.length) yield batch;
}

function runBatches(binary, args, files, cwd) {
  for (const batch of fileBatches(files)) {
    const paths = batch.map((file) => `./${file}`);
    const result = spawnSync(process.execPath, [path.resolve('node_modules', binary), ...args, ...paths], {
      cwd,
      stdio: 'inherit',
      windowsHide: true,
    });
    if (result.error) throw result.error;
    if (result.status !== 0) throw new Error(`${path.basename(binary)} failed`);
  }
}

const TRANSIENT_FILE_ERRORS = new Set(['EPERM', 'EACCES', 'EBUSY']);
// Antivirus scanners and the search indexer can hold files for seconds on Windows, so the retry is
// bounded by elapsed time rather than by attempt count.
const RETRY_BUDGET_MS = 4000;
const FIRST_DELAY_MS = 10;
const MAX_DELAY_MS = 500;

async function retryWindowsFileOperation(operation) {
  const deadline = performance.now() + RETRY_BUDGET_MS;
  for (let delay = FIRST_DELAY_MS; ; delay = Math.min(delay * 2, MAX_DELAY_MS)) {
    try {
      return await operation();
    } catch (error) {
      const remaining = deadline - performance.now();
      if (process.platform !== 'win32' || !TRANSIENT_FILE_ERRORS.has(error?.code) || remaining <= 0) {
        throw error;
      }
      await new Promise((resolve) => setTimeout(resolve, Math.min(delay, remaining)));
    }
  }
}

async function stageFormattedFiles(snapshot, changed, originalDiff) {
  const index = fs.realpathSync(
    git(['rev-parse', '--path-format=absolute', '--git-path', 'index']).replace(/\r?\n$/, ''),
  );
  const gitDirectory = fs.realpathSync(git(['rev-parse', '--absolute-git-dir']).replace(/\r?\n$/, ''));
  // Path-limited commits use a temporary commit index and publish a separate real-index lock.
  if (path.dirname(index) === gitDirectory && /^next-index-\d+\.lock$/.test(path.basename(index)))
    throw new Error(
      'Formatting is required for this path-limited commit. Format the selected files, then retry the same commit.',
    );
  const lock = index + '.lock';
  const indexMode = fs.statSync(index).mode;
  // Use Git's index lock while checking the original staged state and refreshing the private copy.
  fs.closeSync(fs.openSync(lock, 'wx', indexMode));
  let published = false;
  try {
    if ((await readStagedDiff()) !== originalDiff)
      throw new Error('The staged files changed while the hook was checking them. Retry the commit.');

    const privateIndex = path.join(path.dirname(snapshot), 'index');
    fs.copyFileSync(index, privateIndex);
    const env = {
      ...process.env,
      GIT_DIR: gitDirectory,
      GIT_INDEX_FILE: privateIndex,
      GIT_WORK_TREE: snapshot,
    };
    const skipped = [];
    for (const batch of fileBatches(changed)) {
      const entries = git(['--literal-pathspecs', 'ls-files', '-t', '-z', '--', ...batch]);
      for (const entry of entries.split('\0')) {
        if (entry.startsWith('S ')) skipped.push(entry.slice(2));
      }
    }
    const options = { cwd: snapshot, env };
    if (skipped.length)
      git(['update-index', '--no-skip-worktree', '-z', '--stdin'], { ...options, input: nullSeparated(skipped) });
    git(['--literal-pathspecs', 'add', '--sparse', '--pathspec-from-file=-', '--pathspec-file-nul'], {
      ...options,
      input: nullSeparated(changed),
    });
    if (skipped.length)
      git(['update-index', '--skip-worktree', '-z', '--stdin'], { ...options, input: nullSeparated(skipped) });
    fs.copyFileSync(privateIndex, lock);
    fs.chmodSync(lock, indexMode);
    await retryWindowsFileOperation(() => fs.renameSync(lock, index));
    published = true;
  } finally {
    if (!published) {
      try {
        fs.unlinkSync(lock);
      } catch {
        // Best-effort cleanup of our own lock; preserve any primary error.
      }
    }
  }
}

function sameDirectoryIdentity(actual, lexical) {
  return process.platform === 'win32' ? actual.toLowerCase() === lexical.toLowerCase() : actual === lexical;
}

async function syncWorkingFile(target, before, formatted, stagedExecutable) {
  const parent = path.dirname(target);
  let replacement;
  try {
    if (!sameDirectoryIdentity(fs.realpathSync.native(parent), parent)) return;
    const initial = fs.lstatSync(target, { bigint: true, throwIfNoEntry: false });
    if (!initial?.isFile()) return;
    if (stagedExecutable !== undefined && Boolean(initial.mode & 0o100n) !== stagedExecutable) return;
    if (!before.equals(fs.readFileSync(target))) return;

    const temporaryFile = path.join(parent, `.loadwise-format-${randomUUID()}`);
    const mode = Number(initial.mode & 0o7777n);
    const descriptor = fs.openSync(temporaryFile, 'wx', mode);
    replacement = temporaryFile;
    try {
      fs.writeFileSync(descriptor, formatted);
    } finally {
      fs.closeSync(descriptor);
    }
    fs.chmodSync(replacement, mode);

    // Recheck before publishing the complete file. An editor can still race the rename.
    if (!sameDirectoryIdentity(fs.realpathSync.native(parent), parent)) return;
    const current = fs.lstatSync(target, { bigint: true, throwIfNoEntry: false });
    if (
      !current?.isFile() ||
      current.ino !== initial.ino ||
      current.dev !== initial.dev ||
      current.mode !== initial.mode ||
      current.size !== initial.size ||
      current.mtimeNs !== initial.mtimeNs ||
      current.ctimeNs !== initial.ctimeNs ||
      !before.equals(fs.readFileSync(target))
    )
      return;
    fs.renameSync(replacement, target);
    replacement = undefined;
  } catch (error) {
    if (!['ENOENT', 'ENOTDIR', 'ELOOP'].includes(error.code)) throw error;
  } finally {
    if (replacement) await retryWindowsFileOperation(() => fs.rmSync(replacement, { force: true }));
  }
}

async function formatStaged() {
  const workingRoot = fs.realpathSync.native(process.cwd());
  const stagedModes = new Map();
  const originalDiff = await readStagedDiff(stagedModes);
  if (!stagedModes.size) return;
  const files = [...stagedModes.keys()];

  const scratch = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-pre-commit-'));
  const snapshot = path.join(scratch, 'tree');
  try {
    fs.mkdirSync(snapshot);
    const settings = git(['ls-files', '-z', '--', ...projectSettings])
      .split('\0')
      .filter(Boolean);
    const input = nullSeparated([...new Set([...files, ...settings])]);
    const prefix = snapshot.split(path.sep).join('/') + '/';
    git(['checkout-index', '--ignore-skip-worktree-bits', `--prefix=${prefix}`, '-z', '--stdin'], { input });
    const before = new Map(files.map((file) => [file, fs.readFileSync(path.join(snapshot, file))]));

    runBatches('prettier/bin/prettier.cjs', ['--write', '--ignore-unknown', '--log-level', 'warn'], files, snapshot);
    runBatches(
      'oxlint/bin/oxlint',
      ['--deny-warnings', '--no-error-on-unmatched-pattern'],
      files.filter((file) => lintable.test(file)),
      snapshot,
    );

    const changed = files.filter((file) => !before.get(file).equals(fs.readFileSync(path.join(snapshot, file))));
    if (!changed.length) return;
    const trackFileMode = git(['config', '--type=bool', '--default=true', '--get', 'core.filemode']).trim() === 'true';

    // Git detects mode-only working changes according to core.filemode before the index is updated.
    const unstaged = new Set();
    for (const batch of fileBatches(changed)) {
      const diff = git(['--literal-pathspecs', 'diff', '--name-only', '--no-renames', '-z', '--', ...batch]);
      for (const file of diff.split('\0').filter(Boolean)) unstaged.add(file);
    }

    await stageFormattedFiles(snapshot, changed, originalDiff);

    // Keep fully staged working files in sync. A partial file remains byte-for-byte unchanged.
    for (const file of changed) {
      if (unstaged.has(file)) continue;
      const formatted = fs.readFileSync(path.join(snapshot, file));
      const stagedExecutable = trackFileMode ? stagedModes.get(file) === '100755' : undefined;
      try {
        // Retry the identity and content checks too, since an editor can write during the delay.
        const target = path.resolve(workingRoot, file);
        await retryWindowsFileOperation(() => syncWorkingFile(target, before.get(file), formatted, stagedExecutable));
      } catch (error) {
        if (!['EACCES', 'EPERM', 'EBUSY', 'EROFS'].includes(error.code)) throw error;
        console.warn(`Could not synchronize the working copy of ${JSON.stringify(file)} (${error.code}).`);
      }
    }
  } finally {
    fs.rmSync(scratch, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 });
  }
}

try {
  await formatStaged();
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
