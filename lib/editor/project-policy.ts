import { addAbortListener } from 'node:events';
import fs from 'node:fs/promises';
import path from 'node:path';
import { configFileName, jsoncConfigFileName, parseEditorConfigFile } from '../shared/config.js';
import { isPathInsideOrEqual } from '../shared/system/path-inside.js';
import { errorCode } from '../shared/system/error-code.js';

// The CLI loads loadwise.config.jsonc when the folder has no loadwise.config.json. The order is the CLI's precedence.
export const loadwiseConfigFileNames = [configFileName, jsoncConfigFileName];
const maxPolicyKiB = 256;
const maxPolicyBytes = maxPolicyKiB * 1024;

async function readPolicy(filename: string, signal: AbortSignal, checkIdentity = false): Promise<string | undefined> {
  let file;
  const before = checkIdentity ? await fs.lstat(filename, { bigint: true }) : undefined;
  if (before && !before.isFile()) return undefined;
  signal.throwIfAborted();
  const noFollow = checkIdentity ? (fs.constants.O_NOFOLLOW ?? 0) : 0;
  try {
    file = await fs.open(filename, fs.constants.O_RDONLY | fs.constants.O_NONBLOCK | noFollow);
  } catch (error) {
    const code = errorCode(error);
    if (code === 'ENOENT' || code === 'EISDIR') return undefined;
    throw error;
  }
  try {
    signal.throwIfAborted();
    if (before) {
      const opened = await file.stat({ bigint: true });
      signal.throwIfAborted();
      if (!opened.isFile() || before.dev !== opened.dev || before.ino !== opened.ino)
        throw new Error('Inherited config changed before it could be read: ' + filename);
    }
    const stat = await file.stat();
    signal.throwIfAborted();
    if (!stat.isFile()) return undefined;
    const tooLarge = `The editor policy ${filename} exceeds the limit of ${maxPolicyKiB} KiB.`;
    if (stat.size > maxPolicyBytes) throw new Error(tooLarge);
    // Read one byte beyond the limit to detect growth after stat without loading the entire file.
    const buffer = Buffer.alloc(maxPolicyBytes + 1);
    let used = 0;
    while (used < buffer.length) {
      const { bytesRead } = await file.read(buffer, used, buffer.length - used);
      signal.throwIfAborted();
      if (!bytesRead) break;
      used += bytesRead;
    }
    if (used > maxPolicyBytes) throw new Error(tooLarge);
    return buffer.toString('utf8', 0, used);
  } finally {
    await file.close();
  }
}

async function inheritanceBoundary(root: string, signal: AbortSignal): Promise<string> {
  const canonicalRoot = await fs.realpath(root);
  for (let directory = canonicalRoot; ; directory = path.dirname(directory)) {
    signal.throwIfAborted();
    try {
      const git = await fs.lstat(path.join(directory, '.git'));
      signal.throwIfAborted();
      if (git.isDirectory() || git.isFile()) return directory;
    } catch (error) {
      if (errorCode(error) !== 'ENOENT') throw error;
    }
    if (directory === path.dirname(directory)) return canonicalRoot;
  }
}

type PolicyFilesListener = (files: readonly string[]) => void;

async function readProjectCheckers(
  root: string,
  signal: AbortSignal,
  onFiles?: PolicyFilesListener,
): Promise<string[] | undefined> {
  const dependencies = new Set<string>();
  try {
    return await readCheckerPolicy(root, signal, dependencies);
  } finally {
    if (!signal.aborted) onFiles?.([...dependencies]);
  }
}

async function readCheckerPolicy(
  root: string,
  signal: AbortSignal,
  dependencies: Set<string>,
): Promise<string[] | undefined> {
  for (const name of loadwiseConfigFileNames) {
    const filename = path.join(root, name);
    const source = await readPolicy(filename, signal);
    signal.throwIfAborted();
    if (source !== undefined) return readConfigCheckers(root, filename, source, signal, dependencies);
  }
}

async function readConfigCheckers(
  root: string,
  filename: string,
  source: string,
  signal: AbortSignal,
  dependencies: Set<string>,
): Promise<string[] | undefined> {
  let boundary: string | undefined;
  const config = await parseEditorConfigFile(filename, source, signal, async (requested) => {
    boundary ??= await inheritanceBoundary(root, signal);
    let identity;
    try {
      identity = await fs.realpath(requested);
    } catch (error) {
      if (errorCode(error) !== 'ENOENT' && errorCode(error) !== 'ENOTDIR') throw error;
      // Keep watching a deleted policy so restoring it triggers another scan.
      const directory = await fs.realpath(path.dirname(requested)).catch(() => undefined);
      if (directory && isPathInsideOrEqual(boundary, directory)) dependencies.add(requested);
      throw new Error('Cannot find config file ' + requested, { cause: error });
    }
    signal.throwIfAborted();
    if (!isPathInsideOrEqual(boundary, identity))
      throw new Error('Inherited config is outside the editor project: ' + requested);
    const directory = await fs.realpath(path.dirname(requested));
    signal.throwIfAborted();
    if (isPathInsideOrEqual(boundary, directory)) dependencies.add(requested);
    dependencies.add(identity);
    const inherited = await readPolicy(identity, signal, true);
    if (inherited === undefined) throw new Error('Cannot read inherited config file ' + requested);
    return { identity, source: inherited };
  });
  return config.config.checkers;
}

function whileActive<Result>(read: Promise<Result>, signal: AbortSignal): Promise<Result> {
  const aborted = Promise.withResolvers<never>();
  const listener = addAbortListener(signal, () => aborted.reject(signal.reason));
  return Promise.race([read, aborted.promise]).finally(() => listener[Symbol.dispose]());
}

export function createProjectCheckerReader(root: string) {
  let outstanding: Promise<string[] | undefined> | undefined;
  return async (signal: AbortSignal, onFiles?: PolicyFilesListener): Promise<string[] | undefined> => {
    // An obsolete read may still own an OS request. Only opted-in scans wait for it, and only
    // one request per folder can be outstanding. Its results are never used for a newer scan.
    while (outstanding) {
      await whileActive(
        outstanding.then(
          () => undefined,
          () => undefined,
        ),
        signal,
      );
      signal.throwIfAborted();
    }
    signal.throwIfAborted();
    const read = readProjectCheckers(root, signal, onFiles);
    outstanding = read;
    const clear = () => {
      outstanding = undefined;
    };
    void read.then(clear, clear);
    return whileActive(read, signal);
  };
}
