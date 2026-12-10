import { execFile } from 'node:child_process';
import { createHash } from 'node:crypto';
import { addAbortListener } from 'node:events';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';
import type { BigIntStats } from 'node:fs';
import { errorCode } from '../shared/system/error-code.js';
import { configFileName } from '../shared/config.js';

const runGit = promisify(execFile);
const ignoreNames = ['.gitignore', '.ignore'];
const polyglotFiles = /\.(?:py|go|java|cs|rs|rb|php|kt|kts)$/i;
const excludedDirectories = new Set(
  '.git node_modules dist build coverage .next .nuxt .venv venv __pycache__ .cache .turbo target vendor .worktrees'.split(
    ' ',
  ),
);
const maxDirectories = 2048;
const maxEntries = 25_000;
const maxPolicyBytes = 256 * 1024;
const maxSourceBytes = 1024 * 1024;
const maxTotalBytes = 8 * 1024 * 1024;
const selectionTimeoutMs = 600;

interface SelectionStamp {
  content: string;
  generation: string;
}

async function gitSelectionFiles(root: string, repository: string, signal: AbortSignal): Promise<string[]> {
  const options = { cwd: root, signal, windowsHide: true, maxBuffer: 8192, encoding: 'utf8' as const };
  const common = await runGit('git', ['rev-parse', '--path-format=absolute', '--git-common-dir'], options);
  const commonDir = common.stdout.replace(/\r?\n$/, '');
  const infoExclude = path.join(commonDir, 'info', 'exclude');
  const home = os.homedir();
  const xdg = process.env.XDG_CONFIG_HOME || path.join(home, '.config');
  const files = [
    infoExclude,
    path.join(commonDir, 'config'),
    path.join(home, '.gitconfig'),
    path.join(xdg, 'git', 'config'),
  ];
  try {
    const configured = await runGit('git', ['config', '--null', '--path', '--get', 'core.excludesFile'], options);
    const filename = configured.stdout.replace(/\0$/, '');
    return filename ? [...files, path.resolve(root, filename), path.resolve(repository, filename)] : files;
  } catch (error) {
    if (!(error instanceof Error && 'code' in error && error.code === 1)) throw error;
    return [...files, path.join(xdg, 'git', 'ignore')];
  }
}

function statIdentity({ dev, ino, size, mtimeNs, ctimeNs }: BigIntStats): string {
  return [dev, ino, size, mtimeNs, ctimeNs].join(':');
}

function selectionStat(filename: string): Promise<BigIntStats | undefined> {
  return fs.lstat(filename, { bigint: true }).catch((error: unknown) => {
    if (errorCode(error) === 'ENOENT') return undefined;
    throw error;
  });
}

async function selectionFile(
  filename: string,
  maxBytes: number,
  budget: { bytes: number },
  signal: AbortSignal,
): Promise<{ contents: Buffer; generation: string } | undefined> {
  signal.throwIfAborted();
  const link = await selectionStat(filename);
  if (!link) return;
  if (!link.isFile()) throw new Error('Unverifiable polyglot input');
  const file = await fs.open(filename, fs.constants.O_RDONLY | fs.constants.O_NONBLOCK);
  try {
    const stat = await file.stat({ bigint: true });
    const generation = statIdentity(stat);
    if (generation !== statIdentity(link)) throw new Error('Polyglot input changed before reading');
    if (!stat.isFile() || stat.size > BigInt(Math.min(maxBytes, budget.bytes)))
      throw new Error('Polyglot input exceeds the verification budget');
    const size = Number(stat.size);
    budget.bytes -= size;
    const bytes = Buffer.alloc(size + 1);
    let offset = 0;
    while (offset < bytes.length) {
      signal.throwIfAborted();
      const { bytesRead } = await file.read(bytes, offset, bytes.length - offset, offset);
      if (!bytesRead) break;
      offset += bytesRead;
    }
    if (offset !== size || generation !== statIdentity(await file.stat({ bigint: true })))
      throw new Error('Polyglot input changed while reading');
    return { contents: bytes.subarray(0, offset), generation };
  } finally {
    await file.close();
  }
}

async function parentSelectionFiles(root: string, signal: AbortSignal): Promise<Set<string>> {
  const files = new Set([path.join(root, configFileName)]);
  let repository: string | undefined;
  for (let directory = root; ; directory = path.dirname(directory)) {
    signal.throwIfAborted();
    for (const name of ignoreNames) files.add(path.join(directory, name));
    if (!repository) {
      const metadata = await fs.lstat(path.join(directory, '.git')).catch((error: unknown) => {
        if (errorCode(error) !== 'ENOENT') throw error;
      });
      if (metadata) repository = directory;
    }
    if (path.dirname(directory) === directory) break;
  }
  if (repository) for (const filename of await gitSelectionFiles(root, repository, signal)) files.add(filename);
  return files;
}

async function collectSelection(root: string, policy: Set<string>, signal: AbortSignal) {
  const pending = [root];
  const sources: string[] = [];
  const directories = new Map<string, string | undefined>();
  let entries = 0;
  for (const directory of pending) {
    signal.throwIfAborted();
    if (pending.length > maxDirectories) throw new Error('Polyglot input discovery is too large to validate');
    const stat = await selectionStat(directory);
    directories.set(directory, stat && statIdentity(stat));
    for await (const entry of await fs.opendir(directory)) {
      signal.throwIfAborted();
      if (++entries > maxEntries) throw new Error('Polyglot input discovery has too many entries');
      const filename = path.join(directory, entry.name);
      const lower = entry.name.toLowerCase();
      if (ignoreNames.includes(lower)) policy.add(filename);
      if (lower === '.git' && directory !== root) throw new Error('Nested Git ignore scope is unverifiable');
      if (excludedDirectories.has(entry.name)) continue;
      if (entry.isDirectory()) pending.push(filename);
      else if (entry.isFile() && polyglotFiles.test(entry.name)) sources.push(filename);
    }
  }
  return { sources, directories };
}

// Editing an existing JS/TS file says nothing about ignore inputs that never produced a watcher event.
// Validate selection before reuse. If probing fails, the regular scanner remains authoritative.
async function polyglotSelectionStamp(root: string, signal: AbortSignal): Promise<SelectionStamp | undefined> {
  try {
    const policy = await parentSelectionFiles(root, signal);
    const { sources, directories } = await collectSelection(root, policy, signal);
    const content = createHash('sha256');
    const generation = createHash('sha256');
    const budget = { bytes: maxTotalBytes };
    for (const filename of [...new Set([...sources, ...policy])].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))) {
      const file = await selectionFile(
        filename,
        policy.has(filename) ? maxPolicyBytes : maxSourceBytes,
        budget,
        signal,
      );
      content.update(JSON.stringify([filename, file?.contents.length ?? null]));
      if (file) content.update(file.contents);
      generation.update(JSON.stringify([filename, file?.generation ?? null]));
    }
    for (const [directory, initial] of [...directories].sort(([left], [right]) => left.localeCompare(right))) {
      signal.throwIfAborted();
      const stat = await selectionStat(directory);
      const current = stat && statIdentity(stat);
      if (current !== initial) return undefined;
      generation.update(JSON.stringify([directory, current]));
    }
    return { content: content.digest('hex'), generation: generation.digest('hex') };
  } catch {
    return undefined;
  }
}

export function createPolyglotSelectionReader(root: string, timeoutMs = selectionTimeoutMs) {
  let pending: Promise<SelectionStamp | undefined> | undefined;
  return async (signal: AbortSignal): Promise<SelectionStamp | undefined> => {
    // An OS read can outlive its deadline. Limit each folder to one outstanding probe.
    if (pending || signal.aborted) return undefined;
    const deadline = AbortSignal.any([signal, AbortSignal.timeout(timeoutMs)]);
    const read = polyglotSelectionStamp(root, deadline);
    pending = read;
    void read.finally(() => {
      pending = undefined;
    });
    const expired = Promise.withResolvers<undefined>();
    const listener = addAbortListener(deadline, () => expired.resolve(undefined));
    try {
      return await Promise.race([read, expired.promise]);
    } finally {
      listener[Symbol.dispose]();
    }
  };
}
