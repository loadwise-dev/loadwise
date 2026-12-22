// Type-checks the files a fix sweep changed, before and after the edits, and ties each new type
// error to the fix hunks that touched its line.

import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import ts from 'typescript';
import { countBy, newEntries } from './count-delta.js';
import { requireProgram } from './find-program.js';

const CONFIG_NAMES = ['tsconfig.json', 'jsconfig.json'];
const TYPED_SOURCE = /\.[cm]?[jt]sx?$/;
const DIFF_TIMEOUT_MS = 60 * 1000;
// `git diff --no-index` exits 0 for identical files and 1 when they differ; anything else failed.
const DIFF_DIFFERENCES_STATUS = 1;
const HUNK_HEADER = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/gm;
const MAX_NOTE_EXAMPLES = 3;
const CANNOT_FIND_MODULE = 2307;
// Cannot find a Node global or module without @types/node (2580, 2591, 2592), no declaration file
// for a package (7016), a type library missing (2688), and a file outside rootDir because a package
// path resolved to sources (6059).
const MISSING_DEPENDENCY_CODES = new Set([2580, 2591, 2592, 7016, 2688, 6059]);

/** One type error, its file relative to the swept copy. */
interface TypeDiagnostic {
  file: string;
  line: number;
  code: number;
  message: string;
}

/** One applied fix change, its file absolute inside the swept copy. */
interface AppliedChange {
  rule: string;
  file: string;
  line: number;
  lineCount: number;
}

/** A line range a diff replaced: `old*` in the original file, `new*` in the fixed one. */
interface Hunk {
  oldStart: number;
  oldCount: number;
  newStart: number;
  newCount: number;
}

interface NewTypeError extends TypeDiagnostic {
  // The rules whose applied hunk covers this line; `inChangedLine` is false when the error sits on
  // an unchanged line and every rule that edited the file is listed instead.
  rules: string[];
  inChangedLine: boolean;
}

/** `incomplete` records missing or invalid configurations that prevent a reliable type check. */
interface TypeCheckResult {
  newErrors: NewTypeError[];
  notes: string[];
  incomplete: string[];
}

function isInside(file: string, root: string): boolean {
  const relative = path.relative(root, file);
  return relative !== '..' && !relative.startsWith(`..${path.sep}`) && !path.isAbsolute(relative);
}

function nearestConfig(file: string, root: string): string | undefined {
  for (let directory = path.dirname(file); isInside(directory, root); directory = path.dirname(directory)) {
    const config = CONFIG_NAMES.map((name) => path.join(directory, name)).find((candidate) => fs.existsSync(candidate));
    if (config) return config;
    if (directory === root) return undefined;
  }
  return undefined;
}

function parseConfig(configPath: string): ts.ParsedCommandLine | undefined {
  return ts.getParsedCommandLineOfConfigFile(
    configPath,
    { noEmit: true },
    { ...ts.sys, onUnRecoverableConfigFileDiagnostic: () => {} },
  );
}

// `originals` maps an absolute path to its text before the fixes, or undefined for a created file;
// passing it type-checks the original sources, omitting it the fixed ones.
function programDiagnostics(
  parsed: ts.ParsedCommandLine,
  root: string,
  originals?: ReadonlyMap<string, string | undefined>,
): TypeDiagnostic[] {
  const options: ts.CompilerOptions = {
    ...parsed.options,
    noEmit: true,
    incremental: false,
    composite: false,
    declaration: false,
    declarationMap: false,
    emitDeclarationOnly: false,
    tsBuildInfoFile: undefined,
    skipLibCheck: true,
  };
  const host = ts.createCompilerHost(options, true);
  if (originals) {
    const original = (file: string) => originals.get(path.resolve(file));
    const replaced = (file: string) => originals.has(path.resolve(file));
    const { fileExists, readFile, getSourceFile } = host;
    host.fileExists = (file) => (replaced(file) ? original(file) !== undefined : fileExists(file));
    host.readFile = (file) => (replaced(file) ? original(file) : readFile(file));
    host.getSourceFile = (file, language, onError, shouldCreate) => {
      if (!replaced(file)) return getSourceFile(file, language, onError, shouldCreate);
      const text = original(file);
      return text === undefined ? undefined : ts.createSourceFile(file, text, language, true);
    };
  }
  const rootNames = parsed.fileNames.filter((file) => host.fileExists(file));
  const program = ts.createProgram({ rootNames, options, host });
  return ts.getPreEmitDiagnostics(program).flatMap((diagnostic) => {
    const { file } = diagnostic;
    if (diagnostic.category !== ts.DiagnosticCategory.Error || !file || !isInside(file.fileName, root)) return [];
    // The head of a message chain names the error; the rest lists how a file joined the program.
    const message =
      typeof diagnostic.messageText === 'string' ? diagnostic.messageText : diagnostic.messageText.messageText;
    if (isMissingDependency(diagnostic.code, message, options.paths)) return [];
    return [
      {
        file: path.relative(root, file.fileName).split(path.sep).join('/'),
        line: file.getLineAndCharacterOfPosition(diagnostic.start ?? 0).line + 1,
        code: diagnostic.code,
        message,
      },
    ];
  });
}

// The corpus copies have no installed packages, so a fix that adds an import of a package, or of a
// Node module without `@types/node`, gets an error the real project would not have. A missing
// relative module is still reported: that file should exist in the copy. So is one that a `paths`
// alias maps into the project, which a fix may have broken.
function isMissingDependency(code: number, message: string, paths: ts.MapLike<string[]> | undefined): boolean {
  if (MISSING_DEPENDENCY_CODES.has(code)) return true;
  if (code !== CANNOT_FIND_MODULE || /^Cannot find module '\.{1,2}\//.test(message)) return false;
  const specifier = /^Cannot find module '([^']*)'/.exec(message)?.[1];
  return !(specifier !== undefined && matchesPathAlias(specifier, paths));
}

// A `paths` key holds at most one `*`, which matches any text between its prefix and suffix.
function matchesPathAlias(specifier: string, paths: ts.MapLike<string[]> | undefined): boolean {
  return Object.keys(paths ?? {}).some((pattern) => {
    const star = pattern.indexOf('*');
    if (star === -1) return pattern === specifier;
    const prefix = pattern.slice(0, star);
    const suffix = pattern.slice(star + 1);
    return (
      specifier.length >= prefix.length + suffix.length && specifier.startsWith(prefix) && specifier.endsWith(suffix)
    );
  });
}

const diagnosticKey = ({ file, code, message }: TypeDiagnostic): string => `${file} TS${code} ${message}`;

function parseHunks(diff: string): Hunk[] {
  return [...diff.matchAll(HUNK_HEADER)].map((match) => ({
    oldStart: Number(match[1]),
    oldCount: match[2] === undefined ? 1 : Number(match[2]),
    newStart: Number(match[3]),
    newCount: match[4] === undefined ? 1 : Number(match[4]),
  }));
}

function diffHunks(originalFile: string | undefined, fixedFile: string): Hunk[] {
  if (originalFile === undefined) {
    const lineCount = fs.readFileSync(fixedFile, 'utf8').split('\n').length;
    return [{ oldStart: 0, oldCount: 0, newStart: 1, newCount: lineCount }];
  }
  const result = spawnSync(
    requireProgram('git'),
    ['diff', '--no-index', '--no-color', '-U0', '--', originalFile, fixedFile],
    {
      cwd: path.dirname(fixedFile),
      encoding: 'utf8',
      timeout: DIFF_TIMEOUT_MS,
      maxBuffer: 64 * 1024 * 1024,
    },
  );
  if (result.error || (result.status !== 0 && result.status !== DIFF_DIFFERENCES_STATUS))
    throw new Error(`cannot diff ${fixedFile} against its original: ${result.error?.message ?? result.stderr.trim()}`);
  return parseHunks(result.stdout);
}

// A fix edits `lineCount` lines from `line` in the original file; its comment lands just above, so
// a hunk that inserts lines right before the edit belongs to it too.
function rulesForLine(line: number, hunks: readonly Hunk[], changes: readonly AppliedChange[]): string[] | undefined {
  const hunk = hunks.find(({ newStart, newCount }) => newCount > 0 && line >= newStart && line < newStart + newCount);
  if (!hunk) return undefined;
  const oldFirst = hunk.oldCount === 0 ? hunk.oldStart + 1 : hunk.oldStart;
  const oldLast = hunk.oldStart + Math.max(hunk.oldCount, 1);
  const rules = changes
    .filter((change) => change.line <= oldLast && change.line + change.lineCount - 1 >= oldFirst)
    .map((change) => change.rule);
  return [...new Set(rules)].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
}

// Groups the changed source files under their nearest tsconfig.json or jsconfig.json. Files with
// none are returned separately: the sweep cannot type-check them.
function groupByConfig(files: readonly string[], root: string) {
  const byConfig = new Map<string, string[]>();
  const untyped: string[] = [];
  for (const file of files.filter((name) => TYPED_SOURCE.test(name) && !name.endsWith('.d.ts'))) {
    const config = nearestConfig(file, root);
    if (!config) untyped.push(file);
    else byConfig.set(config, [...(byConfig.get(config) ?? []), file]);
  }
  return { byConfig, untyped };
}

// `originalOf` gives the path of a changed file's original text, or undefined for a file the fixes
// created.
function newTypeErrors(
  root: string,
  changes: readonly AppliedChange[],
  originalOf: (file: string) => string | undefined,
): TypeCheckResult {
  const changedFiles = [...new Set(changes.map((change) => change.file))];
  const { byConfig, untyped } = groupByConfig(changedFiles, root);
  const relative = (file: string) => path.relative(root, file).split(path.sep).join('/');
  const incomplete = untyped.map(
    (file) => `no tsconfig.json or jsconfig.json covers ${relative(file)}; not type-checked`,
  );
  const newErrors: NewTypeError[] = [];
  const notes: string[] = [];
  // Every changed file reads as its original text in the baseline, including ones a program
  // imports from outside its own config.
  const originals = new Map(
    changedFiles.map((file) => {
      const original = originalOf(file);
      return [file, original === undefined ? undefined : fs.readFileSync(original, 'utf8')] as const;
    }),
  );
  for (const [configPath, files] of byConfig) {
    const parsed = parseConfig(configPath);
    if (!parsed || parsed.errors.length) {
      incomplete.push(`cannot parse ${relative(configPath)}; ${files.length} changed files not type-checked`);
      continue;
    }
    const included = new Set(parsed.fileNames.map((file) => path.resolve(file)));
    const outside = files.filter((file) => !included.has(file));
    if (outside.length > 0) {
      const examples = outside.slice(0, MAX_NOTE_EXAMPLES).map(relative).join(', ');
      notes.push(
        `${outside.length} changed files are not part of ${relative(configPath)}; not type-checked (${examples})`,
      );
    }
    if (outside.length === files.length) continue;
    const before = programDiagnostics(parsed, root, originals);
    const after = programDiagnostics(parsed, root);
    newErrors.push(...attributeNewErrors(root, before, after, changes, originalOf));
  }
  return { newErrors, notes, incomplete };
}

// An error key that was already reported N times before is new only for its occurrences beyond N;
// those on fixed lines are reported first.
function attributeNewErrors(
  root: string,
  before: readonly TypeDiagnostic[],
  after: readonly TypeDiagnostic[],
  changes: readonly AppliedChange[],
  originalOf: (file: string) => string | undefined,
): NewTypeError[] {
  const beforeCounts = countBy(before, diagnosticKey);
  const afterCounts = countBy(after, diagnosticKey);
  const hunksByFile = new Map<string, Hunk[]>();
  const newErrors: NewTypeError[] = [];
  for (const key of newEntries(afterCounts, beforeCounts)) {
    const candidates = after
      .filter((diagnostic) => diagnosticKey(diagnostic) === key)
      .map((diagnostic) => {
        const file = path.join(root, diagnostic.file);
        if (!hunksByFile.has(file)) hunksByFile.set(file, diffHunks(originalOf(file), file));
        const fileChanges = changes.filter((change) => change.file === file);
        const rules = rulesForLine(diagnostic.line, hunksByFile.get(file) ?? [], fileChanges);
        const fileRules = [...new Set(fileChanges.map((change) => change.rule))].sort((a, b) =>
          a < b ? -1 : a > b ? 1 : 0,
        );
        // A created file's single insertion hunk overlaps no change, so an empty match means no changed line.
        const matched = rules !== undefined && rules.length > 0;
        return { ...diagnostic, rules: matched ? rules : fileRules, inChangedLine: matched };
      })
      .sort((left, right) => Number(right.inChangedLine) - Number(left.inChangedLine));
    newErrors.push(...candidates.slice(0, (afterCounts.get(key) ?? 0) - (beforeCounts.get(key) ?? 0)));
  }
  return newErrors;
}

// Maps a line of a file as earlier fixes left it back to the same line of the original text. A line
// inside an earlier hunk maps to where that hunk began in the original.
function originalLine(line: number, hunks: readonly Hunk[]): number {
  let shift = 0;
  for (const { oldStart, oldCount, newStart, newCount } of hunks) {
    if (newCount > 0 && line >= newStart && line < newStart + newCount) return oldCount === 0 ? oldStart + 1 : oldStart;
    if (newStart + newCount <= line && (newCount > 0 || newStart < line)) shift += newCount - oldCount;
  }
  return line - shift;
}

export { newTypeErrors, parseHunks, rulesForLine, nearestConfig, originalLine, diffHunks };
export type { AppliedChange, Hunk, NewTypeError, TypeCheckResult };
