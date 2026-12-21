import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { createTempDirectory, removeTempDirectory } from '../temp-project.js';
import { collectObservations } from '../../../lib/shared/analysis/scan-cache-observations.js';
import { isOutsideSourceSignal, sourceWatchSpawn } from '../../../lib/shared/analysis/scan-cache-sources.js';

// The watcher resolves every watched read through realpath and remembers successful resolutions for the run.
// These tests run the real wrappers in a child, then mutate links, names and folders mid-run to show the
// remembered resolutions never outlive the entry they resolved: a repointed link or junction, a swapped
// folder, a deleted file or a path that only appears mid-run must still classify like a fresh walk.
const probeFlag = '--probe-source-watch';
// The probe inputs travel in the environment, not argv, so the child never parses caller-supplied paths from its command line.
const probeModeVariable = 'LOADWISE_SOURCE_WATCH_PROBE_MODE';
const probeRepositoryVariable = 'LOADWISE_SOURCE_WATCH_PROBE_REPOSITORY';
const probeExternalVariable = 'LOADWISE_SOURCE_WATCH_PROBE_EXTERNAL';
const countKind = 'loadwise-test:realpath-count';

function read(file: string): void {
  try {
    fs.readFileSync(file);
  } catch {
    // Missing files still count as probes; the classification, not the contents, is under test.
  }
}

function stat(file: string): void {
  try {
    fs.statSync(file);
  } catch {
    // A dangling link throws here; only the watcher's classification matters.
  }
}

// `resolvedPath` looks `fs.realpathSync.native` up on each call, so the probe can count native resolutions.
function countNativeRealpaths(): () => number {
  const original = fs.realpathSync;
  let calls = 0;
  const counting = Object.assign(
    function realpathSync(...call: Parameters<typeof original>) {
      return Reflect.apply(original, fs, call);
    },
    {
      native: function native(...call: Parameters<typeof original.native>) {
        calls += 1;
        return Reflect.apply(original.native, fs, call);
      },
    },
  );
  Reflect.set(fs, 'realpathSync', counting);
  return () => calls;
}

function probe(mode: string, repository: string, external: string): void {
  const inRepo = (...segments: string[]) => path.join(repository, ...segments);
  switch (mode) {
    case 'repeated-reads': {
      // The first watched read resolves the repository roots; count realpaths after that warmup.
      read(inRepo('src', 'warmup.ts'));
      const calls = countNativeRealpaths();
      const before = calls();
      for (let round = 0; round < 3; round++) {
        read(inRepo('src', 'a.ts'));
        stat(inRepo('src', 'a.ts'));
        // Module resolution probes missing siblings with several extensions in the same folder.
        for (const name of ['a.tsx', 'a.d.ts', 'b.ts']) fs.existsSync(inRepo('src', name));
        fs.readdirSync(inRepo('src'));
      }
      // One resolution for src/a.ts and one for src itself cover all 21 operations.
      if (process.send) process.send({ kind: countKind, count: calls() - before });
      return;
    }
    case 'same-stamp-edit': {
      const file = inRepo('src', 'a.ts');
      read(file);
      const entry = fs.statSync(file);
      // Rewrite with the same byte length and put the timestamps back; the read must stay watched and inside.
      fs.writeFileSync(file, 'export const value = 2;\n');
      fs.utimesSync(file, entry.atime, entry.mtime);
      read(file);
      return;
    }
    case 'deleted-and-renamed': {
      read(inRepo('src', 'a.ts'));
      fs.rmSync(inRepo('src', 'a.ts'));
      // A deleted file resolves through its surviving folder, like any missing path.
      stat(inRepo('src', 'a.ts'));
      fs.renameSync(inRepo('src', 'b.ts'), inRepo('src', 'c.ts'));
      stat(inRepo('src', 'b.ts'));
      read(inRepo('src', 'c.ts'));
      return;
    }
    case 'case-spellings': {
      // Case-insensitive systems find the same file; elsewhere the other spellings are missing probes. Neither
      // spelling is outside, and remembered resolutions are keyed by spelling, never folded across cases.
      for (const name of ['Case-File.ts', 'CASE-FILE.TS', 'case-file.ts', 'Case-File.ts']) read(inRepo('src', name));
      return;
    }
    case 'link-outside': {
      read(inRepo('linked.ts'));
      return;
    }
    case 'junction-outside': {
      read(inRepo('shared', 'util.ts'));
      return;
    }
    case 'dangling-link': {
      stat(inRepo('broken', 'x.ts'));
      return;
    }
    case 'repointed-hard-link':
    case 'repointed-junction': {
      // Reads through an in-repository alias stay inside and are remembered.
      read(inRepo('alias', 'util.ts'));
      read(inRepo('alias', 'util.ts'));
      // Swap the alias to an outside folder holding a file of the same name: the next read must re-resolve.
      // A junction is removed like a folder on Windows and like a link elsewhere.
      try {
        fs.rmdirSync(inRepo('alias'));
      } catch {
        fs.unlinkSync(inRepo('alias'));
      }
      fs.symlinkSync(external, inRepo('alias'), 'junction');
      read(inRepo('alias', 'util.ts'));
      return;
    }
    case 'appearing-folder': {
      // A missing path is never remembered, so a folder appearing mid-run resolves through its own links.
      stat(inRepo('vendor', 'lib.ts'));
      stat(inRepo('vendor', 'lib.ts'));
      fs.symlinkSync(external, inRepo('vendor'), 'junction');
      stat(inRepo('vendor', 'lib.ts'));
      return;
    }
    default:
      throw new Error(`unknown probe mode ${mode}`);
  }
}

if (process.argv[2] === probeFlag) {
  const mode = process.env[probeModeVariable];
  const repository = process.env[probeRepositoryVariable];
  const external = process.env[probeExternalVariable];
  if (mode === undefined || repository === undefined || external === undefined) {
    throw new Error('source watch probe started without its inputs');
  }
  probe(mode, repository, external);
} else {
  const fixture = (context: TestContext, files: Record<string, string>) => {
    const base = createTempDirectory('loadwise-source-watch-');
    context.after(() => removeTempDirectory(base));
    const repository = path.join(base, 'repo');
    const external = path.join(base, 'external');
    fs.mkdirSync(repository);
    fs.mkdirSync(external);
    for (const [name, text] of Object.entries(files)) {
      const target = name.startsWith('external/')
        ? path.join(external, name.slice('external/'.length))
        : path.join(repository, name);
      fs.mkdirSync(path.dirname(target), { recursive: true });
      fs.writeFileSync(target, text);
    }
    return { repository, external };
  };

  const collectProbe = async (mode: string, repository: string, external: string) => {
    const watch = sourceWatchSpawn({ topLevel: repository, keyedFiles: [], onOutsideSource() {} });
    const child = childProcess.spawn(process.execPath, [...watch.execArgv, import.meta.filename, probeFlag], {
      env: {
        ...process.env,
        ...watch.env,
        [probeModeVariable]: mode,
        [probeRepositoryVariable]: repository,
        [probeExternalVariable]: external,
      },
      stdio: ['ignore', 'ignore', 'inherit', 'ipc'],
      windowsHide: true,
    });
    const seen = new Map<string, string>();
    let refusals = 0;
    let realpathCount: number | undefined;
    await new Promise<void>((resolve, reject) => {
      child.on('message', (message) => {
        if (isOutsideSourceSignal(message)) refusals++;
        if (typeof message === 'object' && message && 'kind' in message && message.kind === countKind) {
          realpathCount = 'count' in message && typeof message.count === 'number' ? message.count : undefined;
        } else if (!collectObservations(message, seen)) reject(new Error('inconsistent source observations'));
      });
      child.on('error', reject);
      child.on('close', (code) =>
        code === 0 ? resolve() : reject(new Error(`source watch probe exited with ${code}`)),
      );
    });
    return { seen, refusals, realpathCount };
  };

  const fileLinkOrSkip = (context: TestContext, target: string, link: string): boolean => {
    try {
      fs.symlinkSync(target, link, 'file');
      return true;
    } catch (error) {
      if (!(error instanceof Error && 'code' in error && error.code === 'EPERM' && process.platform === 'win32'))
        throw error;
      context.skip('Creating a file symlink needs Windows developer mode or symlink privileges.');
      return false;
    }
  };

  test('repeated reads and sibling probes resolve each path and folder once', async (context) => {
    const { repository, external } = fixture(context, {
      'src/warmup.ts': 'export const warm = 1;\n',
      'src/a.ts': 'export const value = 1;\n',
    });
    const { seen, refusals, realpathCount } = await collectProbe('repeated-reads', repository, external);
    assert.equal(refusals, 0);
    assert.ok(seen.has('src/a.ts'), [...seen.keys()].join(', '));
    // Three rounds touch src/a.ts and its folder; both are resolved natively once and remembered.
    assert.equal(realpathCount, 2);
  });

  test('an edit that restores size and timestamps keeps the file watched and inside', async (context) => {
    const { repository, external } = fixture(context, { 'src/a.ts': 'export const value = 1;\n' });
    const { seen, refusals } = await collectProbe('same-stamp-edit', repository, external);
    assert.equal(refusals, 0);
    // The observation, whose stamp and digest admission checks, is recorded despite the remembered resolution.
    assert.ok(seen.has('src/a.ts'));
  });

  test('deleting and renaming files mid-run keeps later probes inside the repository', async (context) => {
    const { repository, external } = fixture(context, {
      'src/a.ts': 'export const value = 1;\n',
      'src/b.ts': 'export const other = 2;\n',
    });
    const { seen, refusals } = await collectProbe('deleted-and-renamed', repository, external);
    assert.equal(refusals, 0);
    assert.ok(seen.has('src/a.ts'));
    assert.ok(seen.has('src/c.ts'));
  });

  test('differently cased spellings of one file never classify as outside', async (context) => {
    const { repository, external } = fixture(context, { 'src/Case-File.ts': 'export const value = 1;\n' });
    const { seen, refusals } = await collectProbe('case-spellings', repository, external);
    assert.equal(refusals, 0);
    assert.ok(seen.has('src/Case-File.ts'), [...seen.keys()].join(', '));
  });

  test('a file link to an outside target still refuses storage', async (context) => {
    const { repository, external } = fixture(context, { 'external/util.ts': 'export const out = 1;\n' });
    if (!fileLinkOrSkip(context, path.join(external, 'util.ts'), path.join(repository, 'linked.ts'))) return;
    const { refusals } = await collectProbe('link-outside', repository, external);
    assert.equal(refusals, 1);
  });

  test('a junction to an outside folder still refuses storage', async (context) => {
    const { repository, external } = fixture(context, { 'external/util.ts': 'export const out = 1;\n' });
    fs.symlinkSync(external, path.join(repository, 'shared'), 'junction');
    const { refusals } = await collectProbe('junction-outside', repository, external);
    assert.equal(refusals, 1);
  });

  test('a path under a dangling link still refuses storage', async (context) => {
    const { repository, external } = fixture(context, {});
    const gone = path.join(external, 'gone');
    fs.mkdirSync(gone);
    fs.symlinkSync(gone, path.join(repository, 'broken'), 'junction');
    fs.rmdirSync(gone);
    const { refusals } = await collectProbe('dangling-link', repository, external);
    assert.equal(refusals, 1);
  });

  test('repointing an in-repository junction outside mid-run refuses storage on the next read', async (context) => {
    const { repository, external } = fixture(context, {
      'real/util.ts': 'export const value = 1;\n',
      'external/util.ts': 'export const out = 1;\n',
    });
    fs.symlinkSync(path.join(repository, 'real'), path.join(repository, 'alias'), 'junction');
    const { seen, refusals } = await collectProbe('repointed-junction', repository, external);
    // The reads before the swap stayed inside and were observed under both spellings.
    assert.ok(seen.has('real/util.ts'), [...seen.keys()].join(', '));
    assert.equal(refusals, 1);
  });

  test('a hard-linked file behind a repointed junction refuses storage on the next read', async (context) => {
    const { repository, external } = fixture(context, { 'real/util.ts': 'export const value = 1;\n' });
    fs.linkSync(path.join(repository, 'real', 'util.ts'), path.join(external, 'util.ts'));
    fs.symlinkSync(path.join(repository, 'real'), path.join(repository, 'alias'), 'junction');
    const { refusals } = await collectProbe('repointed-hard-link', repository, external);
    assert.equal(refusals, 1);
  });

  test('a folder appearing mid-run resolves through its own links instead of a remembered miss', async (context) => {
    const { repository, external } = fixture(context, { 'external/lib.ts': 'export const out = 1;\n' });
    const { refusals } = await collectProbe('appearing-folder', repository, external);
    assert.equal(refusals, 1);
  });
}
