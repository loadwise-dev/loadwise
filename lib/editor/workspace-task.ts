import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { isDeepStrictEqual } from 'node:util';
import * as ts from 'typescript';
import { editorProblemPattern, editorScanEnd, editorScanStart } from '../shared/formats/editor.js';
import { packageRoot } from '../shared/package-root.js';
import { writeResolvedFileAtomic } from '../shared/system/atomic-write.js';
import { isRecord } from '../shared/system/is-record.js';

const version = '2.0.0';
const label = 'Loadwise: watch';
const ownerPrefix = 'loadwise-';
// VS Code clears diagnostics by owner, so tasks from different project folders need distinct owners.
const workspaceTask = (directory: string, owner: string) => ({
  label,
  type: 'process',
  command: 'node',
  args: [
    directory === packageRoot ? './dist/bin/loadwise.js' : './node_modules/loadwise/dist/bin/loadwise.js',
    'check',
    '--watch',
    '--format',
    'editor',
    ...(directory === packageRoot ? ['--config', './scripts/self-scan/loadwise.config.json'] : []),
  ],
  options: { cwd: '${workspaceFolder}' },
  isBackground: true,
  runOptions: { runOn: 'folderOpen' },
  presentation: { revealProblems: 'always', panel: 'dedicated' },
  problemMatcher: {
    owner,
    source: 'Loadwise',
    fileLocation: 'absolute',
    pattern: { regexp: editorProblemPattern, file: 1, line: 2, column: 3, severity: 4, code: 5, message: 6 },
    background: { beginsPattern: '^' + editorScanStart + '$', endsPattern: '^' + editorScanEnd + '$' },
  },
});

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
  const existing = tasks?.filter((entry: unknown) => isRecord(entry) && entry.label === label) ?? [];
  if (existing.length === 1) {
    const owner: unknown = existing[0].problemMatcher?.owner;
    if (
      typeof owner === 'string' &&
      owner.startsWith(ownerPrefix) &&
      isDeepStrictEqual(existing[0], workspaceTask(directory, owner))
    )
      return source;
  }
  if (existing.length)
    throw new Error(`The task "${label}" already exists in ${file}. Keep it or rename it before running setup.`);

  const syntax = ts.parseJsonText(file, source);
  const root = syntax.statements[0]?.expression;
  if (!root || !ts.isObjectLiteralExpression(root)) throw new Error(`Expected a JSONC object in ${file}.`);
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
    return insertFirst(
      source,
      array.getStart(syntax),
      JSON.stringify(task, null, 2),
      '    ',
      array.elements.length > 0,
    );
  }
  const fields = JSON.stringify({ ...(config.version === undefined ? { version } : {}), tasks: [task] }, null, 2);
  return insertFirst(source, root.getStart(syntax), fields.slice(2, -2), '', root.properties.length > 0);
}

export function setupWorkspaceTask(directory: string): string {
  const folder = path.join(directory, '.vscode');
  const file = path.join(folder, 'tasks.json');
  function readTaskFile(): string | undefined {
    if (fs.lstatSync(folder, { throwIfNoEntry: false })?.isSymbolicLink())
      throw new Error(`Refusing to follow a linked workspace task folder: ${folder}.`);
    const stat = fs.lstatSync(file, { throwIfNoEntry: false });
    if (!stat) return;
    if (!stat.isFile() || stat.nlink > 1) throw new Error(`Expected a regular workspace task file at ${file}.`);
    return fs.readFileSync(file, 'utf8');
  }
  const before = readTaskFile();
  const after = patchTaskFile(directory, file, before ?? '');
  if (after !== before) {
    fs.mkdirSync(folder, { recursive: true });
    writeResolvedFileAtomic(file, after, () => {
      if (readTaskFile() !== before) throw new Error(`${file} changed during setup. Run setup again.`);
    });
  }
  return file;
}

export function hasWorkspaceTask(directory: string): boolean {
  const file = path.join(directory, '.vscode', 'tasks.json');
  try {
    const { config, error } = ts.parseConfigFileTextToJson(file, fs.readFileSync(file, 'utf8'));
    return (
      !error &&
      Array.isArray(config?.tasks) &&
      config.tasks.some((entry: unknown) => isRecord(entry) && entry.label === label)
    );
  } catch {
    return false;
  }
}
