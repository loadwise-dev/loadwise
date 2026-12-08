import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { isDeepStrictEqual } from 'node:util';
import * as ts from 'typescript';
import { editorProblemPattern, editorScanBeginPattern, editorScanEnd } from '../shared/formats/editor.js';
import { cliEntryPath, packageRoot } from '../shared/package-root.js';
import { temporarySibling, writeResolvedFileAtomic } from '../shared/system/atomic-write.js';
import { errorCode } from '../shared/system/error-code.js';
import { isRecord } from '../shared/system/is-record.js';

const version = '2.0.0';
const label = 'Loadwise: watch';
const ownerPrefix = 'loadwise-';
const selfScanConfig = './scripts/self-scan/loadwise.config.json';

function isLoadwiseCheckout(directory: string): boolean {
  return directory === packageRoot && fs.existsSync(path.join(directory, selfScanConfig));
}

function workspaceCli(directory: string): string {
  if (isLoadwiseCheckout(directory)) return './dist/bin/loadwise.js';
  let portable = true;
  for (let folder = directory; ; folder = path.dirname(folder)) {
    const installed = path.join(folder, 'node_modules/loadwise/dist/bin/loadwise.js');
    if (fs.statSync(installed, { throwIfNoEntry: false })?.isFile()) {
      if (!portable) return installed;
      const relative = path.relative(directory, installed).split(path.sep).join('/');
      return relative.startsWith('../') ? relative : './' + relative;
    }
    if (fs.existsSync(path.join(folder, '.git'))) portable = false;
    if (folder === path.dirname(folder)) return cliEntryPath;
  }
}

// VS Code clears diagnostics by owner, so tasks from different project folders need distinct owners.
const workspaceTask = (directory: string, owner: string) => ({
  label,
  type: 'process',
  command: 'node',
  args: [
    workspaceCli(directory),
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
    owner,
    source: 'Loadwise',
    fileLocation: 'absolute',
    pattern: { regexp: editorProblemPattern, line: 1, column: 2, severity: 3, code: 4, message: 5, file: 6 },
    background: { beginsPattern: { regexp: editorScanBeginPattern, file: 1 }, endsPattern: '^' + editorScanEnd + '$' },
  },
});

function matchesWorkspaceTask(directory: string, entry: unknown): boolean {
  if (!isRecord(entry) || !isRecord(entry.problemMatcher)) return false;
  const owner = entry.problemMatcher.owner;
  if (typeof owner !== 'string' || !owner.startsWith(ownerPrefix)) return false;
  const expected = workspaceTask(directory, owner);
  return (
    isDeepStrictEqual(entry, expected) &&
    fs.statSync(path.resolve(directory, expected.args[0]), { throwIfNoEntry: false })?.isFile() === true
  );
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

function patchTaskFile(directory: string, file: string, source: string): string {
  const task = workspaceTask(directory, ownerPrefix + randomUUID());
  if (!source.trim()) return JSON.stringify({ version, tasks: [task] }, null, 2) + '\n';
  const parsed = ts.parseConfigFileTextToJson(file, source);
  if (parsed.error || !isRecord(parsed.config)) throw new Error(`Expected a JSONC object in ${file}.`);
  const config = parsed.config;
  if (config.version !== undefined && config.version !== version)
    throw new Error(`Expected tasks version ${version} in ${file}.`);
  const tasks: unknown = config.tasks;
  if (tasks !== undefined && !Array.isArray(tasks)) throw new Error(`Expected a tasks array in ${file}.`);
  const syntax = ts.parseJsonText(file, source);
  const root = syntax.statements[0]?.expression;
  if (!root || !ts.isObjectLiteralExpression(root)) throw new Error(`Expected a JSONC object in ${file}.`);
  const withVersion = (text: string) =>
    config.version === undefined
      ? insertFirst(text, root.getStart(syntax), `  "version": "${version}"`, '', true)
      : text;
  const existing = tasks?.filter((entry: unknown) => isRecord(entry) && entry.label === label) ?? [];
  if (existing.length === 1 && matchesWorkspaceTask(directory, existing[0])) return withVersion(source);
  if (existing.length)
    throw new Error(`The task "${label}" already exists in ${file}. Keep it or rename it before running setup.`);

  const taskProperties = root.properties.filter(
    (property) =>
      ts.isPropertyAssignment(property) && ts.isStringLiteral(property.name) && property.name.text === 'tasks',
  );
  if (taskProperties.length > 1) throw new Error(`Expected one tasks array in ${file}.`);
  if (taskProperties.length) {
    const property = taskProperties[0];
    if (!ts.isPropertyAssignment(property) || !ts.isArrayLiteralExpression(property.initializer))
      throw new Error(`Expected a tasks array in ${file}.`);
    const array = property.initializer;
    return withVersion(
      insertFirst(source, array.getStart(syntax), JSON.stringify(task, null, 2), '    ', array.elements.length > 0),
    );
  }
  const fields = JSON.stringify({ ...(config.version === undefined ? { version } : {}), tasks: [task] }, null, 2);
  return insertFirst(source, root.getStart(syntax), fields.slice(2, -2), '', root.properties.length > 0);
}

function readTaskFile(file: string): string | undefined {
  const folder = path.dirname(file);
  if (fs.lstatSync(folder, { throwIfNoEntry: false })?.isSymbolicLink())
    throw new Error(`Refusing to follow a linked workspace task folder: ${folder}.`);
  const stat = fs.lstatSync(file, { throwIfNoEntry: false });
  if (!stat) return;
  if (!stat.isFile() || stat.nlink > 1) throw new Error(`Expected a regular workspace task file at ${file}.`);
  return fs.readFileSync(file, 'utf8');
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
    fs.linkSync(temporary, file);
  } catch (error) {
    if (errorCode(error) === 'EEXIST') throw new TaskFileChanged(file);
    throw error;
  } finally {
    fs.rmSync(temporary, { force: true });
  }
}

function replaceTaskFile(file: string, before: string, after: string): void {
  const previous = temporarySibling(file);
  let preservePrevious = false;
  try {
    writeResolvedFileAtomic(file, after, () => {
      if (!fs.existsSync(previous)) {
        if (readTaskFile(file) !== before) throw new TaskFileChanged(file);
        fs.linkSync(file, previous);
      }
      const captured = fs.lstatSync(previous, { bigint: true });
      const current = fs.lstatSync(file, { bigint: true, throwIfNoEntry: false });
      if (current?.ino !== captured.ino || current.dev !== captured.dev || fs.readFileSync(previous, 'utf8') !== before)
        throw new TaskFileChanged(file);
    });
    // The original file stays linked without holding a Windows handle open across the rename.
    const replaced = fs.readFileSync(previous, 'utf8');
    if (replaced === before) return;
    try {
      writeResolvedFileAtomic(file, replaced, () => {
        if (readTaskFile(file) !== after) throw new TaskFileChanged(file);
      });
    } catch (error) {
      preservePrevious = true;
      throw new Error(`A competing task edit is preserved at ${previous}.`, { cause: error });
    }
    throw new TaskFileChanged(file);
  } finally {
    if (!preservePrevious) fs.rmSync(previous, { force: true });
  }
}

export function setupWorkspaceTask(directory: string): string {
  const folder = path.join(directory, '.vscode');
  const file = path.join(folder, 'tasks.json');
  const before = readTaskFile(file);
  const after = patchTaskFile(directory, file, before ?? '');
  if (after !== before) {
    fs.mkdirSync(folder, { recursive: true });
    try {
      if (before === undefined) linkNewTaskFile(file, after);
      else replaceTaskFile(file, before, after);
    } catch (error) {
      if (!(error instanceof TaskFileChanged) || !hasWorkspaceTask(directory)) throw error;
    }
  }
  return file;
}

export function hasWorkspaceTask(directory: string): boolean {
  const file = path.join(directory, '.vscode', 'tasks.json');
  try {
    const { config, error } = ts.parseConfigFileTextToJson(file, fs.readFileSync(file, 'utf8'));
    return (
      !error &&
      config?.version === version &&
      Array.isArray(config.tasks) &&
      config.tasks.some((entry: unknown) => matchesWorkspaceTask(directory, entry))
    );
  } catch {
    return false;
  }
}

export function workspaceTaskDirectory(directory: string): string | undefined {
  for (let folder = directory; ; folder = path.dirname(folder)) {
    if (hasWorkspaceTask(folder)) return folder;
    if (folder === path.dirname(folder) || fs.existsSync(path.join(folder, '.git'))) return;
  }
}
