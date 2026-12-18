import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import childProcess, { execFileSync } from 'node:child_process';
import { syncBuiltinESMExports } from 'node:module';
import { test } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import { listProjectFiles, readAtBase, readManyAtBase } from '../../lib/performance/contracts/git-files.js';

// Git runs by absolute path on Windows behind leading global options (`-c`/`-C` pairs and flags such as
// `--no-optional-locks`), so match by name and skip them.
function gitSubcommand(command: unknown, args: unknown): string[] | undefined {
  if (typeof command !== 'string' || !Array.isArray(args)) return undefined;
  if (
    path
      .basename(command)
      .replace(/\.exe$/i, '')
      .toLowerCase() !== 'git'
  )
    return undefined;
  let start = 0;
  while (String(args[start]).startsWith('-')) start += args[start] === '-c' || args[start] === '-C' ? 2 : 1;
  return args.slice(start);
}

function git(root: string, ...args: string[]) {
  execFileSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@example.com', ...args], { cwd: root, stdio: 'ignore' });
}

test('batched base reads match one git show per file, including multi-byte text and missing files', (context) => {
  const root = tempDirectory(context, 'loadwise-git-files-');
  git(root, 'init', '-q');
  const files: Record<string, string> = {
    'src/ascii.ts': 'export const plain = 1;\n',
    'src/unicode.ts': "export const greeting = 'مرحبا \\u0041 — ✓';\n",
    'src/empty.ts': '',
  };
  // More files than one batch holds, so the chunk boundary is crossed.
  for (let index = 0; index < 70; index++)
    files[`src/many/file-${index}.ts`] = `export const value${index} = ${index};\n`;
  for (const [name, text] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), text);
  }
  fs.mkdirSync(path.join(root, 'src/tree'));
  fs.writeFileSync(path.join(root, 'src/tree/inner.ts'), 'export {};\n');
  git(root, 'add', '.');
  git(root, 'commit', '-q', '-m', 'base');

  const requested = [...Object.keys(files), 'src/absent.ts', 'src/tree'];
  // A file the batch reports missing is answered there; only the tree entry falls back to `git show`.
  const shown: string[] = [];
  const originalSpawn = childProcess.spawnSync;
  const spawns = context.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof originalSpawn>) => {
    const [command, args] = call;
    const [subcommand, revision] = gitSubcommand(command, args) ?? [];
    if (subcommand === 'show') shown.push(String(revision));
    return originalSpawn(...call);
  });
  syncBuiltinESMExports();
  let batched: Map<string, string | null>;
  try {
    batched = new Map(readManyAtBase('HEAD', requested, root));
  } finally {
    spawns.mock.restore();
    syncBuiltinESMExports();
  }
  assert.deepEqual(shown, ['HEAD:./src/tree']);
  assert.deepEqual([...batched.keys()], requested);
  for (const file of requested) assert.equal(batched.get(file), readAtBase('HEAD', file, root), file);
  assert.equal(batched.get('src/unicode.ts'), files['src/unicode.ts']);
  assert.equal(batched.get('src/absent.ts'), null);
});

test('listProjectFiles leaves out entries Git records as symbolic links', (context) => {
  const root = tempDirectory(context, 'loadwise-git-files-links-');
  git(root, 'init', '-q');
  fs.writeFileSync(path.join(root, 'regular.ts'), 'export {};\n');
  fs.writeFileSync(path.join(root, 'link.ts'), 'regular.ts');
  const blob = execFileSync('git', ['hash-object', '-w', 'link.ts'], { cwd: root, encoding: 'utf8' }).trim();
  git(root, 'update-index', '--add', '--cacheinfo', `120000,${blob},link.ts`);
  assert.deepEqual(listProjectFiles(root), ['regular.ts']);
});
