import fs from 'node:fs';
import path from 'node:path';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { createInterface } from 'node:readline';
import { promisify } from 'node:util';
import { childEnvironment } from '../shared/system/child-environment.js';
import {
  syntaxError,
  compatibilityMatch,
  retryCompatibility,
  csharpCandidate,
  grammarGapCandidate,
  parseAstGrepMatch,
} from '../shared/analysis/polyglot-compatibility.js';
import {
  performanceExtensions,
  reliabilityExtensions,
  sharedExtensions,
} from '../shared/analysis/polyglot-extensions.js';
import { findAstGrepBinary } from '../shared/system/ast-grep-binary.js';
import { packagePath } from '../shared/package-root.js';
import { CliUsageError } from '../shared/system/sentry.js';
import type { Finding, SkippedFile } from '../shared/types.js';
import type { AstGrepMatch } from './types/ast-grep-match.js';
import { toPosixPath } from '../shared/system/posix-path.js';
import { createGlobMatcher } from '../shared/system/glob.js';
import { isRecord } from '../shared/system/is-record.js';
import { relativeInside } from '../shared/system/path-inside.js';

interface PolyglotFinding extends Finding {
  file: string;
  line: number;
  column: number;
}

interface PolyglotScan {
  scannedFiles: number;
  skippedFiles: 0 | SkippedFile[];
  findings: PolyglotFinding[];
}

// fs.promises.realpath is the JS implementation; only the native one keeps Windows casing.
const realpathNative = promisify(fs.realpath.native);

const configByPillar = {
  performance: packagePath('polyglot/performance/sgconfig.yml'),
  reliability: packagePath('polyglot/reliability/sgconfig.yml'),
};
const skipOnlyParseErrors = new Set([
  'polyglot-parse-error-kotlin',
  'polyglot-parse-error-php',
  'polyglot-parse-error-ruby',
]);
const excludedDirectories =
  '!**/{node_modules,dist,build,coverage,.next,.nuxt,.venv,venv,__pycache__,.cache,.turbo,target,vendor,.worktrees}';
const excludedDirectoryNames = new Set([
  '.git',
  'node_modules',
  'dist',
  'build',
  'coverage',
  '.next',
  '.nuxt',
  '.venv',
  'venv',
  '__pycache__',
  '.cache',
  '.turbo',
  'target',
  'vendor',
  '.worktrees',
]);

type IgnoreCheck = (fileBase: string, file: string, subtree?: boolean) => boolean;

async function collectNonIgnoredDirectory(
  directory: string,
  isIgnored: IgnoreCheck,
  sourceExtensions: ReadonlySet<string>,
): Promise<{ items: string[]; excluded: string[] }> {
  const entries = await fs.promises.readdir(directory, { withFileTypes: true });
  const items: string[] = [];
  const excluded: string[] = [];
  for (const entry of entries) {
    const fullPath = path.join(directory, entry.name);
    if (entry.isDirectory()) {
      if (excludedDirectoryNames.has(entry.name)) continue;
      if (isIgnored(process.cwd(), fullPath, true)) {
        excluded.push(fullPath);
        continue;
      }
      const nested = await collectNonIgnoredDirectory(fullPath, isIgnored, sourceExtensions);
      for (const item of nested.items) items.push(item);
      for (const item of nested.excluded) excluded.push(item);
      continue;
    }
    if (!entry.isFile() || !sourceExtensions.has(path.extname(entry.name).toLowerCase())) continue;
    if (isIgnored(process.cwd(), fullPath)) {
      excluded.push(fullPath);
      continue;
    }
    items.push(fullPath);
  }
  if (!excluded.length && items.length) return { items: [directory], excluded };
  if (!items.length && excluded.length) return { items, excluded: [directory] };
  return { items, excluded };
}

function excludeLiteral(relative: string): string {
  return '--globs=!/' + relative.replaceAll(/[\\*?[\]{}]/g, '\\$&');
}

// Split at the first differing character. A shorter name that ends here needs an exact
// exclusion, since a wildcard would also hide its longer siblings.
function prefixGroups(names: string[]) {
  let shared = 0;
  for (const character of names[0]) {
    if (!names.every((name) => name.startsWith(character, shared))) break;
    shared += character.length;
  }
  const groups = new Map<string, string[]>();
  for (const name of names) {
    const point = name.codePointAt(shared);
    const next = point === undefined ? '' : String.fromCodePoint(point);
    const glob = excludeLiteral(name.slice(0, shared + next.length)) + (next ? '*' : '');
    if (!groups.has(glob)) groups.set(glob, []);
    groups.get(glob)?.push(name);
  }
  return [...groups];
}

// Passing retained files explicitly bypasses .gitignore and .ignore. Keep the directory as
// the native input and, for a long exclusion list, exclude sibling prefixes in each half.
function exclusionBatches(directory: string, items: string[], excluded: string[], budget: number): string[][] {
  const relative = (file: string) => toPosixPath(path.relative(directory, file));
  const ignored = new Set(excluded.map(relative));
  const batches: string[][] = [];
  function partition(outside: string[], names?: string[]): boolean {
    const omitted = names ? names.filter((name) => ignored.has(name)) : [...ignored];
    if (names && omitted.length === names.length) return true;
    const args = [...outside];
    let used = outside.reduce((sum, glob) => sum + argCost(glob), argCost(directory));
    if (used > budget) return false;
    for (const name of omitted) {
      const glob = excludeLiteral(name);
      used += argCost(glob);
      if (used > budget) break;
      args.push(glob);
    }
    if (used <= budget) {
      batches.push(args);
      return true;
    }
    const groups = prefixGroups(names ?? [...ignored, ...items.map(relative)]);
    if (groups.length < 2) return false;
    const middle = Math.floor(groups.length / 2);
    const left = groups.slice(0, middle);
    const right = groups.slice(middle);
    for (const [included, siblings] of [
      [left, right],
      [right, left],
    ]) {
      const guards = [...outside, ...siblings.map(([glob]) => glob)];
      if (
        !partition(
          guards,
          included.flatMap(([, members]) => members),
        )
      )
        return false;
    }
    return true;
  }
  return partition([]) ? batches : [];
}

// The scanner reports paths as given, but process.cwd() is the real path, so a symlinked
// spelling (macOS /var -> /private/var) must be compared through its real path.
function relativeToCwd(filePath: string): string {
  const cwd = process.cwd();
  const normalized = relativeInside(cwd, filePath) ?? realRelativeToCwd(cwd, filePath) ?? path.relative(cwd, filePath);
  return toPosixPath(normalized);
}

// Best effort: a file deleted after the scanner reported it keeps its original spelling instead of failing the scan.
function realRelativeToCwd(cwd: string, filePath: string): string | undefined {
  try {
    return relativeInside(cwd, fs.realpathSync(filePath));
  } catch {
    return undefined;
  }
}

async function applyIgnoreFilter(
  inputs: Set<string>,
  explicitFiles: Set<string>,
  isIgnored: IgnoreCheck | undefined,
  sourceExtensions: ReadonlySet<string>,
  budget: number,
) {
  const directoryGlobs = new Map<string, string[][]>();
  if (!isIgnored) return { inputs, explicitFiles, directoryGlobs };
  const filteredInputs = new Set<string>();
  const filteredExplicit = new Set<string>();
  for (const input of inputs) {
    if (explicitFiles.has(input)) {
      if (!isIgnored(process.cwd(), input)) {
        filteredInputs.add(input);
        filteredExplicit.add(input);
      }
      continue;
    }
    const { items, excluded } = await collectNonIgnoredDirectory(input, isIgnored, sourceExtensions);
    if (!excluded.length) {
      filteredInputs.add(input);
      continue;
    }
    if (!items.length) continue;
    filteredInputs.add(input);
    directoryGlobs.set(input, exclusionBatches(input, items, excluded, budget));
  }
  return { inputs: filteredInputs, explicitFiles: filteredExplicit, directoryGlobs };
}

async function retryRules(configPath: string, language: string, disabledRules: readonly string[], file: string) {
  const name = language.toLowerCase();
  // A rule set may cover fewer languages than the scan globs, so a language without rules retries the parse check alone.
  const rule = await fs.promises
    .readFile(path.join(path.dirname(configPath), 'rules', name + '.yml'), 'utf8')
    .catch((error: unknown) => {
      if (error instanceof Error && 'code' in error && error.code === 'ENOENT') return '';
      throw error;
    });
  const error = {
    id: 'polyglot-parse-error-' + name,
    language,
    severity: 'warning',
    rule: { kind: 'ERROR' },
    message: 'The parser encountered invalid or unsupported syntax.',
  };
  // Stdin retries have no original path or command-line severity flags. Keep the exclusions
  // from the bundled rule documents, including test paths like **/*_test.go.
  const { parse } = await import('yaml');
  const filename = toPosixPath(path.resolve(file));
  const enabled = rule.split(/^---[ \t]*\r?$/m).filter((document) => {
    if (!document.trim() || disabledRules.includes(/^id:[ \t]*(\S+)/m.exec(document)?.[1] ?? '')) return false;
    if (!/^ignores:/m.test(document)) return true;
    const metadata: unknown = parse(document);
    if (!isRecord(metadata) || !Array.isArray(metadata.ignores)) return true;
    return !createGlobMatcher(metadata.ignores.filter((value): value is string => typeof value === 'string'))(filename);
  });
  // A retry can expose a second candidate hidden inside a previous parser error.
  const candidate = language === 'CSharp' ? csharpCandidate : grammarGapCandidate(language);
  if (candidate) enabled.push(JSON.stringify(candidate));
  return [...enabled, JSON.stringify(error)].join('\n---\n');
}

const requestBudgetReviewReasons = new Map([
  ['go-http-call-without-deadline', 'The caller or transport may provide its own timeout policy.'],
  ['python-requests-without-timeout', 'The caller may provide a timeout or streaming policy.'],
]);

function finding(file: string, match: AstGrepMatch): PolyglotFinding {
  const { line: row, column } = match.range.start;
  const contextualReason = requestBudgetReviewReasons.get(match.ruleId);
  return {
    file,
    line: row + 1,
    column: column + 1,
    ruleId: match.ruleId,
    message: match.message,
    ...(contextualReason && { contextualReason }),
  };
}

export async function resolveAstGrepBinary(): Promise<string | undefined> {
  return findAstGrepBinary(path.dirname(packagePath('package.json')));
}

export async function diskCasedPath(input: string): Promise<string> {
  const { root } = path.parse(input);
  let current = root;
  for (const segment of input.slice(root.length).split(path.sep).filter(Boolean)) {
    const candidate = path.join(current, segment);
    // A symlink's target basename is not an entry of its parent directory, so the given name stays.
    if ((await fs.promises.lstat(candidate)).isSymbolicLink()) {
      current = candidate;
      continue;
    }
    const actualName = path.basename(await realpathNative(candidate));
    current = path.join(current, actualName.toLowerCase() === segment.toLowerCase() ? actualName : segment);
  }
  return current;
}

async function resolveInputs(
  paths: readonly string[],
  sourceExtensions: ReadonlySet<string>,
): Promise<{ inputs: Set<string>; explicitFiles: Set<string> }> {
  const inputs = new Set<string>();
  const explicitFiles = new Set<string>();
  for (const requested of new Set(paths)) {
    let input = path.resolve(requested);
    const stat = await fs.promises.stat(input).catch((error: NodeJS.ErrnoException) => {
      if (error.code === 'ENOENT' || error.code === 'ENOTDIR') return undefined;
      throw error;
    });
    if (!stat) throw new CliUsageError('Polyglot input does not exist: ' + input);
    if (!stat.isDirectory() && !(stat.isFile() && sourceExtensions.has(path.extname(input).toLowerCase()))) {
      const suffixes = new Intl.ListFormat('en-GB', { type: 'disjunction' }).format(sourceExtensions);
      throw new CliUsageError(`Expected a directory${suffixes ? ` or a ${suffixes} file` : ''}: ${input}`);
    }
    if (process.platform === 'darwin') {
      // The default macOS volume ignores case, so a differently cased spelling of the same file
      // must not be scanned twice. Every component takes its on-disk case, so a directory input and
      // a file inside it share one spelling; symlinked components keep the name they were given.
      input = await diskCasedPath(input);
    } else if (process.platform === 'win32') {
      // Preserve symlinks and distinct entries in case-sensitive directories.
      const actual = await realpathNative(input);
      if (actual.toLowerCase() === input.toLowerCase()) input = actual;
    }
    inputs.add(input);
    if (stat.isFile()) explicitFiles.add(input);
  }
  return { inputs, explicitFiles };
}

const rubyModelEvidenceRule = 'ruby-active-record-model-evidence';
const rubyLookupRule = 'ruby-active-record-query-in-loop';

function externalRubyModel(match: AstGrepMatch): string | undefined {
  return match.ruleId === rubyLookupRule ? match.metaVariables?.single?.EXTERNAL?.text : undefined;
}

function registerRubyModel(models: Set<string>, directory: string, name: string): void {
  models.add(directory + '/' + name);
  if (directory.endsWith('/app/models')) models.add(directory.slice(0, -'/models'.length) + '/' + name);
}

// Restrict cross-file constants to siblings or the same Rails app. Never read beyond
// the scanner's inputs or let a skipped model file provide evidence.
function rubyLookups(
  evidence: ReadonlyMap<string, AstGrepMatch[]>,
  replacedFiles: ReadonlySet<string>,
): PolyglotFinding[] {
  const models = new Set<string>();
  const candidates: { file: string; match: AstGrepMatch; model: string }[] = [];
  for (const [file, matches] of evidence) {
    if (replacedFiles.has(file)) continue;
    const directory = toPosixPath(path.dirname(path.resolve(file)));
    for (const match of matches) {
      if (match.ruleId === rubyModelEvidenceRule) registerRubyModel(models, directory, match.text);
      const model = externalRubyModel(match);
      if (model) candidates.push({ file, match, model });
    }
  }
  return candidates.flatMap(({ file, match, model }) => {
    const directory = toPosixPath(path.dirname(path.resolve(file)));
    const app = directory.replace(/^(.*\/app)\/.*$/, '$1');
    return models.has(directory + '/' + model) || models.has(app + '/' + model) ? [finding(file, match)] : [];
  });
}

async function finalizePolyglotFindings(
  binary: string,
  configPath: string,
  findings: PolyglotFinding[],
  evidence: ReadonlyMap<string, AstGrepMatch[]>,
  disabledRules: readonly string[],
): Promise<{ findings: PolyglotFinding[]; skippedFiles: SkippedFile[] }> {
  const replacedFiles = new Set<string>();
  const recoveredFindings: PolyglotFinding[] = [];
  const skippedFiles: SkippedFile[] = [];
  for (const [file, matches] of evidence) {
    const error = matches.find(syntaxError);
    if (!error) continue;
    replacedFiles.add(file);
    const retry = await retryCompatibility(
      binary,
      configPath,
      (language) => retryRules(configPath, language, disabledRules, file),
      path.resolve(file),
      matches,
    );
    if (!retry) {
      const { line, column, message } = finding(file, error);
      if (skipOnlyParseErrors.has(error.ruleId)) {
        skippedFiles.push({ file, reason: `Line ${line}, column ${column}: ${message}` });
        continue;
      }
      throw new CliUsageError(`${file}:${line}:${column}: ${message}`);
    }
    for (const match of retry) recoveredFindings.push(finding(file, match));
  }
  const completeFindings = replacedFiles.size
    ? findings.filter((match) => !replacedFiles.has(match.file)).concat(recoveredFindings)
    : findings;
  for (const lookup of rubyLookups(evidence, replacedFiles)) completeFindings.push(lookup);
  completeFindings.sort(
    (left, right) =>
      left.file.localeCompare(right.file) ||
      left.line - right.line ||
      left.column - right.column ||
      left.ruleId.localeCompare(right.ruleId),
  );
  // Explicit files can overlap with a directory passed on the same command line.
  const unique = completeFindings.filter((entry, index) => {
    const previous = completeFindings[index - 1];
    return (
      !previous ||
      previous.file !== entry.file ||
      previous.line !== entry.line ||
      previous.column !== entry.column ||
      previous.ruleId !== entry.ruleId
    );
  });
  return { findings: unique, skippedFiles };
}

function polyglotArgBudget(): number {
  return process.platform === 'win32' ? 24_000 : 100_000;
}

function argCost(arg: string): number {
  return (process.platform === 'win32' ? arg.length : Buffer.byteLength(arg, 'utf8')) + 1;
}

function batchCommandInputs(budget: number, inputs: readonly string[]): string[][] {
  if (!inputs.length) return [];
  const batches: string[][] = [];
  let current: string[] = [];
  let used = 0;
  for (const input of inputs) {
    const cost = argCost(input);
    if (current.length && used + cost > budget) {
      batches.push(current);
      current = [];
      used = 0;
    }
    current.push(input);
    used += cost;
  }
  if (current.length) batches.push(current);
  return batches;
}

function isArgSizeError(error: unknown): boolean {
  if (!(error instanceof Error)) return false;
  const code = 'code' in error ? String(error.code) : '';
  return (
    code === 'E2BIG' ||
    code === 'ENAMETOOLONG' ||
    /E2BIG|argument list too long|command line.*too long/i.test(error.message)
  );
}

async function runPolyglotBatchWithSplit(options: PolyglotBatchOptions): Promise<void> {
  try {
    await runPolyglotBatch(options);
  } catch (error) {
    if (options.batchInputs.length <= 1 || !isArgSizeError(error)) throw error;
    const mid = Math.floor(options.batchInputs.length / 2);
    await runPolyglotBatchWithSplit({ ...options, batchInputs: options.batchInputs.slice(0, mid) });
    await runPolyglotBatchWithSplit({ ...options, batchInputs: options.batchInputs.slice(mid) });
  }
}

interface PolyglotBatchOptions {
  binary: string;
  cwd?: string;
  baseArgs: readonly string[];
  batchInputs: readonly string[];
  findings: PolyglotFinding[];
  evidence: Map<string, AstGrepMatch[]>;
  scanned: Set<string>;
  skippedFiles: Map<string, SkippedFile>;
  skippedPaths: Set<string>;
}

async function runPolyglotBatch({
  binary,
  cwd,
  baseArgs,
  batchInputs,
  findings,
  evidence,
  scanned,
  skippedFiles,
  skippedPaths,
}: PolyglotBatchOptions): Promise<void> {
  const child = spawn(binary, [...baseArgs, '--', ...batchInputs], {
    cwd,
    env: childEnvironment(),
    stdio: ['ignore', 'pipe', 'pipe'],
    windowsHide: true,
  });
  let finished = false;
  let failure: string | undefined;
  async function readMatches() {
    for await (const line of createInterface({ input: child.stdout, crlfDelay: Infinity })) {
      const match = parseAstGrepMatch(line);
      if (!match) continue;
      const file = relativeToCwd(match.file);
      if (!compatibilityMatch(match) && match.ruleId !== rubyModelEvidenceRule && !externalRubyModel(match)) {
        findings.push(finding(file, match));
      } else {
        if (!evidence.has(file)) evidence.set(file, []);
        evidence.get(file)?.push(match);
      }
    }
  }
  function recordFileStatus(filePath: string, status: string) {
    if (status.startsWith('language=') || status === 'skipped=emptyFile') {
      scanned.add(path.resolve(filePath));
      return;
    }
    const relative = relativeToCwd(filePath);
    skippedPaths.add(path.resolve(filePath));
    if (!skippedFiles.has(relative)) skippedFiles.set(relative, { file: relative, reason: status });
  }
  async function readScanStatus() {
    for await (const line of createInterface({ input: child.stderr, crlfDelay: Infinity })) {
      const file = line.match(/^sg: entity\|file\|(.+): (language=\w+,appliedRuleCount=\d+|skipped=\w+)$/);
      if (file) {
        recordFileStatus(file[1], file[2]);
      } else if (/^sg: summary\|file: scannedFileCount=\d+,skippedFileCount=\d+/.test(line)) {
        finished = true;
      } else if (!line.startsWith('sg: ')) {
        failure ||= line.trim();
      }
    }
  }
  try {
    const [[code, signal]] = await Promise.all([once(child, 'close'), readMatches(), readScanStatus()]);
    if (code !== 0 || failure) throw new Error(failure || 'ast-grep failed: ' + (signal ?? code));
    if (!finished) throw new Error('ast-grep did not report a scan summary.');
  } catch (error) {
    if (child.exitCode === null && child.signalCode === null) child.kill();
    throw error;
  }
}

async function scanPolyglot(
  configPath: string,
  paths: readonly string[],
  isIgnored?: IgnoreCheck,
  disabledRules: readonly string[] = [],
  sourceExtensions: ReadonlySet<string> = sharedExtensions,
): Promise<PolyglotScan> {
  if (!paths.length) throw new CliUsageError('Pass at least one source file or directory to polyglot.');
  const resolved = await resolveInputs(paths, sourceExtensions);
  const baseArgs = [
    'scan',
    '--config',
    configPath,
    '--custom-languages',
    'ignore',
    '--json=stream',
    '--inspect=entity',
    '--globs',
    excludedDirectories,
    ...disabledRules.map((ruleId) => `--off=${ruleId}`),
  ];
  const baseCost = baseArgs.reduce((sum, arg) => sum + argCost(arg), argCost('--'));
  const budget = Math.max(1024, polyglotArgBudget() - baseCost);
  const { inputs, explicitFiles, directoryGlobs } = await applyIgnoreFilter(
    resolved.inputs,
    resolved.explicitFiles,
    isIgnored,
    sourceExtensions,
    budget,
  );
  if (!inputs.size) return { scannedFiles: 0, skippedFiles: 0, findings: [] };
  const binary = await resolveAstGrepBinary();
  if (!binary) {
    const reason =
      'The optional ast-grep binary is unavailable. Run npm install --include=optional in the project that provides Loadwise.';
    console.error(reason);
    const skippedFiles = [...inputs].map((input) => ({ file: path.relative(process.cwd(), input) || '.', reason }));
    return { scannedFiles: 0, skippedFiles, findings: [] };
  }
  const findings: PolyglotFinding[] = [];
  const evidence = new Map<string, AstGrepMatch[]>();
  const scanned = new Set<string>();
  const skippedFiles = new Map<string, SkippedFile>();
  const skippedPaths = new Set<string>();
  const shared = { binary, findings, evidence, scanned, skippedFiles, skippedPaths };
  for (const [directory, batches] of directoryGlobs) {
    inputs.delete(directory);
    if (!batches.length) {
      const file = relativeToCwd(directory) || '.';
      skippedFiles.set(file, { file, reason: 'Configured exclusions exceed the ast-grep command-line limit.' });
    }
    for (const globs of batches) {
      await runPolyglotBatch({
        ...shared,
        cwd: directory,
        baseArgs: [...baseArgs, ...globs],
        batchInputs: [directory],
      });
    }
  }
  for (const batchInputs of batchCommandInputs(budget, [...inputs])) {
    await runPolyglotBatchWithSplit({ ...shared, baseArgs, batchInputs });
  }
  for (const input of explicitFiles) {
    if (!scanned.has(input) && !skippedPaths.has(input))
      throw new CliUsageError('No polyglot scan result for explicit source file: ' + input);
  }
  if (!scanned.size && !skippedFiles.size) throw new CliUsageError('No supported source files were scanned.');
  const finalized = await finalizePolyglotFindings(binary, configPath, findings, evidence, disabledRules);
  for (const skipped of finalized.skippedFiles) {
    scanned.delete(path.resolve(skipped.file));
    skippedFiles.set(skipped.file, skipped);
  }
  return {
    scannedFiles: scanned.size,
    skippedFiles: skippedFiles.size ? [...skippedFiles.values()] : 0,
    findings: finalized.findings,
  };
}

/** Run the ast-grep polyglot performance or reliability checks on the given files or directories. */
async function checkPolyglot(
  paths: readonly string[],
  pillar: keyof typeof configByPillar = 'performance',
  isIgnored?: IgnoreCheck,
  advisoryEnabled?: (ruleId: string) => boolean,
): Promise<PolyglotScan> {
  const disabledRules =
    pillar === 'reliability' && advisoryEnabled
      ? [...requestBudgetReviewReasons.keys()].filter((ruleId) => !advisoryEnabled(ruleId))
      : [];
  return scanPolyglot(
    configByPillar[pillar],
    paths,
    isIgnored,
    disabledRules,
    pillar === 'performance' ? performanceExtensions : reliabilityExtensions,
  );
}

export { checkPolyglot, rubyModelEvidenceRule, scanPolyglot };
export type { PolyglotFinding, PolyglotScan };
