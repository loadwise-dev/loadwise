import fs from 'node:fs';
import path from 'node:path';
import type { BigIntStats } from 'node:fs';
import { rejectDuplicateKeys } from './query-policy.js';
import { errorCode } from './system/error-code.js';
import { isRecord } from './system/is-record.js';
import { isPathInside } from './system/path-inside.js';

export interface DeclarativeImportRule {
  ruleId: string;
  module: string;
  message: string;
  level: 'warn' | 'error';
}

const packedFilename = /\.loadwise-rules\.json$/;
const slug = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;
const maxPackBytes = 1024 * 1024;
const packReadFlags = fs.constants.O_RDONLY | (fs.constants.O_NONBLOCK ?? 0) | (fs.constants.O_NOFOLLOW ?? 0);

function packCandidate(directory: string, requested: string): string {
  const candidate = path.resolve(directory, requested);
  if (path.isAbsolute(requested) || !isPathInside(directory, candidate)) {
    throw new Error('Rule pack paths must be relative and stay within the config directory: ' + requested);
  }
  if (!packedFilename.test(requested)) throw new Error('Expected a .loadwise-rules.json file: ' + requested);
  return candidate;
}

function checkPackLocation(directory: string, filename: string, requested: string): void {
  if (!isPathInside(directory, filename)) {
    throw new Error('Rule pack paths must stay within the config directory: ' + requested);
  }
}

function invalidPackFile(requested: string): Error {
  return new Error('Rule pack must be a regular JSON file of at most 1 MiB: ' + requested);
}

function checkPackFile(stat: BigIntStats, requested: string): void {
  if (!stat.isFile() || stat.size > maxPackBytes) throw invalidPackFile(requested);
}

function checkOpenedPack(checked: BigIntStats, opened: BigIntStats, requested: string): void {
  if (checked.dev !== opened.dev || checked.ino !== opened.ino) {
    throw new Error('Rule pack changed while opening: ' + requested);
  }
  checkPackFile(opened, requested);
}

function resolvePack(directory: string, requested: string, onDependency?: (filename: string) => void): string {
  const candidate = packCandidate(directory, requested);
  let real: string;
  try {
    real = fs.realpathSync(candidate);
  } catch (error) {
    // A config can be saved before the new pack is written.
    if (errorCode(error) === 'ENOENT') onDependency?.(candidate);
    throw new Error('Cannot find rule pack ' + candidate, { cause: error });
  }
  checkPackLocation(fs.realpathSync(directory), real, requested);
  // Watch the configured path, including any links, even if the pack contents are being edited.
  onDependency?.(candidate);
  return real;
}

function packSource(buffer: Buffer, used: number, requested: string): string {
  if (used > maxPackBytes) throw invalidPackFile(requested);
  return buffer.toString('utf8', 0, used);
}

function readPack(filename: string, requested: string): string {
  const checked = fs.lstatSync(filename, { bigint: true });
  checkPackFile(checked, requested);
  const descriptor = fs.openSync(filename, packReadFlags);
  try {
    checkOpenedPack(checked, fs.fstatSync(descriptor, { bigint: true }), requested);
    const buffer = Buffer.alloc(maxPackBytes + 1);
    let used = 0;
    while (used < buffer.length) {
      const bytesRead = fs.readSync(descriptor, buffer, used, buffer.length - used, null);
      if (!bytesRead) break;
      used += bytesRead;
    }
    return packSource(buffer, used, requested);
  } finally {
    fs.closeSync(descriptor);
  }
}

async function readEditorPack(filename: string, requested: string, signal: AbortSignal): Promise<string> {
  const checked = await fs.promises.lstat(filename, { bigint: true });
  signal.throwIfAborted();
  checkPackFile(checked, requested);
  const file = await fs.promises.open(filename, packReadFlags);
  try {
    signal.throwIfAborted();
    const opened = await file.stat({ bigint: true });
    signal.throwIfAborted();
    checkOpenedPack(checked, opened, requested);
    const buffer = Buffer.alloc(maxPackBytes + 1);
    let used = 0;
    while (used < buffer.length) {
      const { bytesRead } = await file.read(buffer, used, buffer.length - used);
      signal.throwIfAborted();
      if (!bytesRead) break;
      used += bytesRead;
    }
    return packSource(buffer, used, requested);
  } finally {
    await file.close();
  }
}

function parsePack(source: string, filename: string): unknown {
  const json = source.replace(/^\uFEFF/, '');
  try {
    const result: unknown = JSON.parse(json);
    rejectDuplicateKeys(json, 'rule pack key');
    return result;
  } catch (error) {
    throw new Error('Invalid JSON rule pack ' + filename, { cause: error });
  }
}

function validSlug(value: unknown): value is string {
  return typeof value === 'string' && value.length <= 64 && slug.test(value);
}

function cleanText(value: unknown): value is string {
  return typeof value === 'string' && value.length <= 500 && value.trim().length > 0 && !/[\r\n]/.test(value);
}

function validateImportRule(value: unknown, namespace: string, label: string): DeclarativeImportRule {
  if (!isRecord(value) || !validSlug(value.id)) throw new Error(label + ' needs a lower-case hyphenated rule ID.');
  if (value.kind !== 'forbid-static-import') throw new Error(label + ' has an unsupported rule kind.');
  if (!Object.keys(value).every((key) => ['id', 'kind', 'module', 'message', 'level'].includes(key))) {
    throw new Error(label + ' contains unsupported rule fields.');
  }
  if (!cleanText(value.module) || value.module !== value.module.trim() || !cleanText(value.message)) {
    throw new Error(label + ' needs a literal module specifier and a single-line message.');
  }
  const level = value.level ?? 'warn';
  if (level !== 'warn' && level !== 'error') throw new Error(label + ' level must be "warn" or "error".');
  return { ruleId: 'project-' + namespace + '--' + value.id, module: value.module, message: value.message, level };
}

function addPackRules(
  source: string,
  filename: string,
  rules: Map<string, DeclarativeImportRule>,
  builtInIds: ReadonlySet<string>,
): void {
  const pack = parsePack(source, filename);
  if (
    !isRecord(pack) ||
    pack.version !== 1 ||
    !validSlug(pack.namespace) ||
    !Array.isArray(pack.rules) ||
    !pack.rules.length ||
    !Object.keys(pack).every((key) => ['version', 'namespace', 'rules'].includes(key))
  ) {
    throw new Error(filename + ' needs a version 1 rule pack with a namespace and at least one rule.');
  }
  for (const [index, value] of pack.rules.entries()) {
    const rule = validateImportRule(value, pack.namespace, filename + ' rules[' + index + ']');
    if (builtInIds.has(rule.ruleId) || rules.has(rule.ruleId))
      throw new Error(filename + ': duplicate rule ID ' + rule.ruleId);
    rules.set(rule.ruleId, rule);
  }
}

export function loadRulePacks(
  directory: string,
  paths: readonly string[],
  builtInIds: ReadonlySet<string>,
  onDependency?: (filename: string) => void,
): DeclarativeImportRule[] {
  const rules = new Map<string, DeclarativeImportRule>();
  for (const requested of paths) {
    const filename = resolvePack(directory, requested, onDependency);
    addPackRules(readPack(filename, requested), filename, rules, builtInIds);
  }
  return [...rules.values()];
}

export async function loadEditorRulePacks(
  directory: string,
  paths: readonly string[],
  builtInIds: ReadonlySet<string>,
  signal: AbortSignal,
): Promise<DeclarativeImportRule[]> {
  signal.throwIfAborted();
  const realDirectory = await fs.promises.realpath(directory);
  const rules = new Map<string, DeclarativeImportRule>();
  for (const requested of paths) {
    signal.throwIfAborted();
    const candidate = packCandidate(directory, requested);
    const filename = await fs.promises.realpath(candidate).catch((cause: unknown) => {
      throw new Error('Cannot find rule pack ' + candidate, { cause });
    });
    signal.throwIfAborted();
    checkPackLocation(realDirectory, filename, requested);
    const source = await readEditorPack(filename, requested, signal);
    signal.throwIfAborted();
    addPackRules(source, filename, rules, builtInIds);
  }
  return [...rules.values()];
}
