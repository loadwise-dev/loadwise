import { randomInt } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { isDeepStrictEqual } from 'node:util';
import semver from 'semver';
import { readFixText } from '../shared/fix/read-fix-text.js';
import { ReversalLockBusy, withReversalLock } from '../shared/fix/reversal-lock.js';
import { editorProblemPattern, editorScanBeginPattern, editorScanEnd } from '../shared/formats/editor.js';
import { cliEntryPath, packageRoot } from '../shared/package-root.js';
import { temporarySibling, writeResolvedFileAtomic } from '../shared/system/atomic-write.js';
import { errorCode } from '../shared/system/error-code.js';
import { isRecord } from '../shared/system/is-record.js';
import { parseJsonc } from '../shared/system/jsonc-tree.js';
import type { JsoncNode } from '../shared/system/jsonc-tree.js';
import { editorServerCli, editorServerVersion } from './setup-server.js';

const version = '2.0.0';
const label = 'Loadwise: watch';
const ownerPrefix = 'loadwise-';
const selfScanConfig = './scripts/self-scan/loadwise.config.json';

function isLoadwiseCheckout(directory: string): boolean {
  return (
    fs.realpathSync.native(directory) === fs.realpathSync.native(packageRoot) &&
    fs.existsSync(path.join(directory, selfScanConfig))
  );
}

/** Find a task-compatible install in the project or a folder above it. */
export function projectCli(directory: string): string | undefined {
  if (isLoadwiseCheckout(directory)) return './dist/bin/loadwise.js';
  let portable = true;
  for (let folder = directory; ; folder = path.dirname(folder)) {
    const distribution = path.join(folder, 'node_modules/loadwise/dist');
    const installed = path.join(distribution, 'bin/loadwise.js');
    // Older installed packages can launch the CLI but cannot produce the built-in matcher format.
    const editorFormat = path.join(distribution, 'lib/shared/formats/editor.js');
    if (
      fs.statSync(installed, { throwIfNoEntry: false })?.isFile() &&
      fs.statSync(editorFormat, { throwIfNoEntry: false })?.isFile()
    ) {
      if (!portable) return installed;
      const relative = path.relative(directory, installed).split(path.sep).join('/');
      return relative.startsWith('../') ? relative : './' + relative;
    }
    if (fs.existsSync(path.join(folder, '.git'))) portable = false;
    if (folder === path.dirname(folder)) return undefined;
  }
}

// Leave the owner unset for portable tasks so editors isolate each folder's diagnostics.
const workspaceTask = (directory: string, owner: string | undefined, cli: string) => ({
  label,
  type: 'process',
  command: 'node',
  args: [
    cli,
    'check',
    '--watch',
    '--format',
    'editor',
    ...(isLoadwiseCheckout(directory) ? ['--config', selfScanConfig] : []),
  ],
  options: { cwd: '${workspaceFolder}' },
  isBackground: true,
  runOptions: { runOn: 'folderOpen' },
  presentation: { revealProblems: 'always', panel: 'dedicated' },
  problemMatcher: {
    ...(owner === undefined ? {} : { owner }),
    source: 'Loadwise',
    fileLocation: 'absolute',
    pattern: { regexp: editorProblemPattern, line: 1, column: 2, severity: 3, code: 4, message: 5, file: 6 },
    background: { beginsPattern: { regexp: editorScanBeginPattern, file: 1 }, endsPattern: '^' + editorScanEnd + '$' },
  },
});

function generatedWorkspaceCli(directory: string, entry: unknown): string | undefined {
  if (!isRecord(entry) || !isRecord(entry.problemMatcher) || !Array.isArray(entry.args)) return;
  const owner = entry.problemMatcher.owner;
  const cli = entry.args[0];
  if (typeof cli !== 'string') return;
  if (owner !== undefined && (typeof owner !== 'string' || !owner.startsWith(ownerPrefix))) return;
  if (isDeepStrictEqual(entry, workspaceTask(directory, owner, cli))) return cli;
}

// A moved or removed install can still be migrated. Leave user-supplied wrapper scripts alone.
function canMigrateCli(cli: string): boolean {
  if (cli === cliEntryPath) return true;
  const installed = '/node_modules/loadwise/dist/bin/loadwise.js';
  const normalized = cli.replaceAll('\\', '/');
  if (!normalized.endsWith(installed)) return false;
  const prefix = normalized.slice(0, -installed.length);
  return path.win32.isAbsolute(cli) || prefix === '.' || prefix.split('/').every((part) => part === '..');
}

const propertiesNamed = (object: JsoncNode | undefined, name: string) =>
  object?.kind === 'object' ? object.members.filter((member) => member.name === name) : [];

function cliArgument(task: JsoncNode | undefined): JsoncNode | undefined {
  const argumentsProperties = propertiesNamed(task, 'args');
  if (argumentsProperties.length !== 1) return;
  const args = argumentsProperties[0].value;
  const first = args.kind === 'array' ? args.members[0]?.value : undefined;
  return first?.kind === 'string' ? first : undefined;
}

function insertFirst(source: string, opening: number, item: string, indent: string, populated: boolean): string {
  const lineEnding = source.includes('\r\n') ? '\r\n' : '\n';
  const body = item
    .split('\n')
    .map((line) => indent + line)
    .join(lineEnding);
  const next = source.slice(opening + 1);
  return source.slice(0, opening + 1) + lineEnding + body + (populated ? ',' : '') + lineEnding + next;
}

function patchTaskFile(directory: string, file: string, source: string, cli: string): string {
  const task = workspaceTask(directory, undefined, cli);
  if (!source.trim()) return JSON.stringify({ version, tasks: [task] }, null, 2) + '\n';
  const root = parseJsonc(source);
  if (!root || !isRecord(root.value)) throw new Error(`Expected a JSONC object in ${file}.`);
  const config = root.value;
  if (config.version !== undefined && config.version !== version)
    throw new Error(`Expected tasks version ${version} in ${file}.`);
  const tasks: unknown = config.tasks;
  if (tasks !== undefined && !Array.isArray(tasks)) throw new Error(`Expected a tasks array in ${file}.`);
  if (root.kind !== 'object') throw new Error(`Expected a JSONC object in ${file}.`);
  const withVersion = (text: string) =>
    config.version === undefined ? insertFirst(text, root.start, `  "version": "${version}"`, '', true) : text;
  const taskProperties = propertiesNamed(root, 'tasks');
  if (taskProperties.length > 1) throw new Error(`Expected one tasks array in ${file}.`);
  if (taskProperties.length) {
    const array = taskProperties[0].value;
    if (array.kind !== 'array') throw new Error(`Expected a tasks array in ${file}.`);
    const existing =
      tasks
        ?.map((entry: unknown, index: number) =>
          isRecord(entry) && entry.label === label ? { entry, index } : undefined,
        )
        .filter((item) => item !== undefined) ?? [];
    if (existing.length === 1) {
      const [{ entry, index }] = existing;
      const oldCli = generatedWorkspaceCli(directory, entry);
      if (oldCli === task.args[0]) return withVersion(source);
      const original = cliArgument(array.members[index]?.value);
      if (oldCli !== undefined && original?.value === oldCli && canMigrateCli(oldCli)) {
        return withVersion(source.slice(0, original.start) + JSON.stringify(task.args[0]) + source.slice(original.end));
      }
    }
    if (existing.length)
      throw new Error(`The task "${label}" already exists in ${file}. Keep it or rename it before running setup.`);
    return withVersion(
      insertFirst(source, array.start, JSON.stringify(task, null, 2), '    ', array.members.length > 0),
    );
  }
  const fields = JSON.stringify({ ...(config.version === undefined ? { version } : {}), tasks: [task] }, null, 2);
  return insertFirst(source, root.start, fields.slice(2, -2), '', root.members.length > 0);
}

function recoverTaskLink(file: string): void {
  const folder = path.dirname(file);
  if (!fs.lstatSync(folder, { throwIfNoEntry: false })?.isDirectory()) return;
  const task = fs.lstatSync(file, { bigint: true, throwIfNoEntry: false });
  if (!task?.isFile() || task.nlink < 2n) return;
  const stageName = /^\.tasks\.json\.[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\.tmp$/;
  for (const name of fs.readdirSync(folder)) {
    if (!stageName.test(name)) continue;
    const sibling = path.join(folder, name);
    const staged = fs.lstatSync(sibling, { bigint: true, throwIfNoEntry: false });
    if (staged?.isFile() && staged.dev === task.dev && staged.ino === task.ino) {
      fs.rmSync(sibling, { force: true });
    }
  }
}

function checkTaskFolder(folder: string): void {
  if (fs.lstatSync(folder, { throwIfNoEntry: false })?.isSymbolicLink())
    throw new Error(`Refusing to follow a linked workspace task folder: ${folder}.`);
}

function readTaskFile(file: string): string | undefined {
  checkTaskFolder(path.dirname(file));
  const stat = fs.lstatSync(file, { throwIfNoEntry: false });
  if (!stat) return;
  if (!stat.isFile() || stat.nlink > 1) throw new Error(`Expected a regular workspace task file at ${file}.`);
  return readFixText(file);
}

class TaskFileChanged extends Error {
  constructor(file: string) {
    super(`${file} changed during setup. Run setup again.`);
  }
}

function linkNewTaskFile(file: string, after: string): void {
  const temporary = temporarySibling(file);
  try {
    fs.writeFileSync(temporary, after, { flag: 'wx' });
    try {
      fs.linkSync(temporary, file);
    } catch (error) {
      if (!['EXDEV', 'EPERM', 'ENOTSUP', 'EOPNOTSUPP', 'ENOSYS'].includes(errorCode(error) ?? '')) throw error;
      // A rename could overwrite a task created by the editor while setup was staging ours.
      fs.copyFileSync(temporary, file, fs.constants.COPYFILE_EXCL);
    }
  } catch (error) {
    if (errorCode(error) === 'EEXIST') throw new TaskFileChanged(file);
    throw error;
  } finally {
    fs.rmSync(temporary, { force: true });
  }
}

function withTaskClaim<Result>(folder: string, write: () => Result): Result {
  const delays = [10, 20, 40, 80, 160, 320];
  const pause = new Int32Array(new SharedArrayBuffer(Int32Array.BYTES_PER_ELEMENT));
  for (let attempt = 0; ; attempt++) {
    try {
      return withReversalLock(folder, '.loadwise-tasks', write);
    } catch (error) {
      if (!(error instanceof ReversalLockBusy) || attempt >= delays.length) throw error;
      // Stagger simultaneous contenders so they do not keep publishing claims in lockstep.
      Atomics.wait(pause, 0, 0, delays[attempt] + randomInt(delays[attempt]));
    }
  }
}

function keepServer(cli: string, fallback: string): boolean {
  const installed = editorServerVersion(cli);
  if (!installed) return false;
  if (fallback === cliEntryPath) return true;
  const requested = editorServerVersion(fallback);
  return requested !== null && semver.gte(installed, requested);
}

/** A null fallback tries the project or an existing up-to-date task before provisioning a server. */
export function setupWorkspaceTask(directory: string, fallback: null): string | undefined;
export function setupWorkspaceTask(directory: string, fallback?: string): string;
export function setupWorkspaceTask(directory: string, fallback: string | null = cliEntryPath): string | undefined {
  const folder = path.join(directory, '.vscode');
  const file = path.join(folder, 'tasks.json');
  checkTaskFolder(folder);
  fs.mkdirSync(folder, { recursive: true });
  return withTaskClaim(folder, () => {
    recoverTaskLink(file);
    const before = readTaskFile(file);
    const local = projectCli(directory);
    const selected = local ?? fallback ?? editorServerCli();
    const matches = (cli: string) => cli === selected || (!local && keepServer(cli, selected));
    if (before && workspaceRunner(directory, matches, before)) return file;
    // Report conflicts on the first pass, before downloading a server for an unusable task.
    const after = patchTaskFile(directory, file, before ?? '', selected);
    if (!local && fallback === null) return;
    if (after === before) return file;
    try {
      if (before === undefined) linkNewTaskFile(file, after);
      else
        writeResolvedFileAtomic(file, after, () => {
          if (readTaskFile(file) !== before) throw new TaskFileChanged(file);
        });
    } catch (error) {
      if (!(error instanceof TaskFileChanged) || !workspaceRunner(directory, matches)) throw error;
    }
    return file;
  });
}

/** Whether the folder has the generated task, running the project's CLI or the per-user server. */
export function hasWorkspaceTask(directory: string): boolean {
  return !!workspaceRunner(directory, (cli) => recognizedCli(directory, cli));
}

function recognizedCli(directory: string, cli: string): boolean {
  return editorServerVersion(cli) !== null || cli === (projectCli(directory) ?? cliEntryPath);
}

export function configuredTaskCli(directory: string, taskVersion: unknown, task: unknown): string | undefined {
  if (taskVersion !== version) return;
  const cli = generatedWorkspaceCli(directory, task);
  if (
    cli &&
    recognizedCli(directory, cli) &&
    fs.statSync(path.resolve(directory, cli), { throwIfNoEntry: false })?.isFile()
  )
    return cli;
}

export function workspaceTaskServer(directory: string): string | null {
  return workspaceRunner(directory, (cli) => editorServerVersion(cli) !== null) ?? null;
}

function workspaceRunner(directory: string, matches: (cli: string) => boolean, source?: string): string | undefined {
  try {
    const content = source ?? readTaskFile(path.join(directory, '.vscode', 'tasks.json'));
    if (!content) return;
    const root = parseJsonc(content);
    if (propertiesNamed(root, 'tasks').length !== 1) return;
    const config = root?.value;
    if (!isRecord(config) || config.version !== version || !Array.isArray(config.tasks)) return;
    const tasks = config.tasks.filter((entry: unknown) => isRecord(entry) && entry.label === label);
    if (tasks.length !== 1) return;
    const cli = generatedWorkspaceCli(directory, tasks[0]);
    if (cli && matches(cli) && fs.statSync(path.resolve(directory, cli), { throwIfNoEntry: false })?.isFile())
      return cli;
  } catch {
    return;
  }
}
