// Runs `loadwise perf`, `loadwise rel` and `loadwise sec` on the JS and native engines for each project and fails
// when their results differ.
// Usage: node dist/scripts/engine-parity.js [--require-scanned-files] [projectDir ...]. With no projects it scans the repos in
// bench/corpus/manifest.json under ../loadwise-corpus.

import path from 'node:path';
import { spawnSync } from 'node:child_process';
import type { SpawnSyncReturns } from 'node:child_process';
import type { Finding } from '../lib/shared/types.js';
import { packageRoot } from '../lib/shared/package-root.js';
import { parseJsonFile } from '../lib/shared/system/read-json.js';

const LOADWISE_DIR = packageRoot;
const CLI_PATH = path.join(LOADWISE_DIR, 'dist/bin/loadwise.js');
const MANIFEST_PATH = path.join(LOADWISE_DIR, 'bench', 'corpus', 'manifest.json');
const DEFAULT_CORPUS_DIR = path.join(LOADWISE_DIR, '..', 'loadwise-corpus');
const ENGINES = ['js', 'native'] as const;
type Engine = (typeof ENGINES)[number];
// These checkers report from the shared source pass, so each must agree across engines.
const COMMANDS = ['perf', 'rel', 'sec'];
const RUN_TIMEOUT_MS = 20 * 60 * 1000;
const MAX_OUTPUT_BYTES = 1024 * 1024 * 1024;
const NOT_COMPARABLE_EXIT_CODE = 2;
const MAX_EXAMPLES_PER_RULE = 5;
const FINDINGS_EXIT_CODE = 1;
const SKIPPED_FILES_EXIT_CODE = 2;
const REQUIRE_SCANNED_FILES_FLAG = '--require-scanned-files';

type KeyedFinding = Pick<Finding, 'file' | 'line' | 'column' | 'ruleId'>;

/** A finding location read back from its key. */
interface ParsedKey {
  ruleId: string;
  file: string;
  line: string;
  column: string;
}

/** The parts of `loadwise perf --json` output the comparison reads. */
interface EngineReport {
  engine?: string;
  findings?: Finding[];
  scannedFiles?: unknown;
  skippedFiles?: unknown;
}

interface EngineRun {
  exitCode: number | null;
  stderrFirstLine: string;
  result: EngineReport | null;
}

type EngineComparison =
  | { kind: 'not-comparable'; reason: string }
  | {
      kind: 'same' | 'different';
      onlyJs: ParsedKey[];
      onlyNative: ParsedKey[];
      scannedDiffers: boolean;
      skippedDiffers: boolean;
    };

const findingKey = ({ file, line, column, ruleId }: KeyedFinding): string => `${ruleId}\0${file}\0${line}\0${column}`;

function parseKey(key: string): ParsedKey {
  const [ruleId, file, line, column] = key.split('\0');
  return { ruleId, file, line, column };
}

function keySet(findings: readonly Finding[] | undefined): Set<string> {
  return new Set((findings ?? []).map((finding) => findingKey(finding)));
}

function difference(left: ReadonlySet<string>, right: ReadonlySet<string>): ParsedKey[] {
  return [...left].filter((key) => !right.has(key)).map(parseKey);
}

const normalizeList = (value: unknown): string =>
  JSON.stringify(
    Array.isArray(value)
      ? value.map((entry) => JSON.stringify(entry)).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
      : (value ?? null),
  );

// The two engines word a parse failure differently, so skipped files are compared by file alone.
const skippedFileNames = (value: unknown): unknown =>
  Array.isArray(value) ? value.map((entry) => (typeof entry?.file === 'string' ? entry.file : entry)) : value;

// A scan that skips a file it cannot parse exits 2 but still reports every other file, so it is
// compared too; the skipped lists must then match like the findings do.
function completedExit(run: EngineRun): boolean {
  if (run.exitCode === 0 || run.exitCode === FINDINGS_EXIT_CODE) return true;
  const skipped = run.result?.skippedFiles;
  return run.exitCode === SKIPPED_FILES_EXIT_CODE && Array.isArray(skipped) && skipped.length > 0;
}

// A run is { exitCode, stderrFirstLine, result } where result is the parsed --json output (or
// null).
function isComparable(
  run: EngineRun,
  engine: Engine,
  minimumScannedFiles: number,
): run is EngineRun & { result: EngineReport & { scannedFiles: number } } {
  const scannedFiles = run.result?.scannedFiles;
  return (
    completedExit(run) &&
    run.result?.engine === engine &&
    Array.isArray(run.result.findings) &&
    typeof scannedFiles === 'number' &&
    Number.isInteger(scannedFiles) &&
    scannedFiles >= minimumScannedFiles
  );
}

function compareRuns(jsRun: EngineRun, nativeRun: EngineRun, requireScannedFiles = false): EngineComparison {
  const minimumScannedFiles = requireScannedFiles ? 1 : 0;
  const jsComparable = isComparable(jsRun, 'js', minimumScannedFiles);
  if (!jsComparable || !isComparable(nativeRun, 'native', minimumScannedFiles)) {
    const [failed, engine] = jsComparable ? [nativeRun, 'native'] : [jsRun, 'js'];
    const { engine: reportedEngine, scannedFiles } = failed.result ?? {};
    const expected =
      `expected a complete ${engine} report with an integer scannedFiles >= ${minimumScannedFiles} ` +
      `(received ${reportedEngine ?? 'no engine'}, scannedFiles ${JSON.stringify(scannedFiles) ?? 'missing'}, exit ${failed.exitCode})`;
    // Without a report, stderr says why; with one, stderr usually opens with an unrelated coverage
    // note, so the report's own state comes first.
    const reason = failed.result
      ? [expected, failed.stderrFirstLine].filter(Boolean).join('; stderr: ')
      : failed.stderrFirstLine || expected;
    return { kind: 'not-comparable', reason };
  }
  const jsKeys = keySet(jsRun.result.findings);
  const nativeKeys = keySet(nativeRun.result.findings);
  const onlyJs = difference(jsKeys, nativeKeys);
  const onlyNative = difference(nativeKeys, jsKeys);
  const scannedDiffers = jsRun.result.scannedFiles !== nativeRun.result.scannedFiles;
  const skippedDiffers =
    normalizeList(skippedFileNames(jsRun.result.skippedFiles)) !==
    normalizeList(skippedFileNames(nativeRun.result.skippedFiles));
  const same = !onlyJs.length && !onlyNative.length && !scannedDiffers && !skippedDiffers;
  return { kind: same ? 'same' : 'different', onlyJs, onlyNative, scannedDiffers, skippedDiffers };
}

function groupByRule(locations: readonly ParsedKey[]): Map<string, ParsedKey[]> {
  const groups = new Map<string, ParsedKey[]>();
  for (const location of locations) {
    const group = groups.get(location.ruleId);
    if (group) group.push(location);
    else groups.set(location.ruleId, [location]);
  }
  return groups;
}

function formatGroups(label: string, locations: readonly ParsedKey[]): string[] {
  const lines: string[] = [];
  for (const [ruleId, group] of [...groupByRule(locations)].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))) {
    lines.push(`  ${label} ${ruleId}: ${group.length}`);
    for (const { file, line, column } of group.slice(0, MAX_EXAMPLES_PER_RULE)) {
      lines.push(`    ${file}:${line}:${column}`);
    }
  }
  return lines;
}

function formatComparison(project: string, comparison: EngineComparison): string[] {
  if (comparison.kind === 'not-comparable') return [`${project}: not comparable (${comparison.reason})`];
  if (comparison.kind === 'same') return [`${project}: same`];
  const { onlyJs, onlyNative, scannedDiffers, skippedDiffers } = comparison;
  const lines = [`${project}: DIFFERENT (only-js ${onlyJs.length}, only-native ${onlyNative.length})`];
  if (scannedDiffers) lines.push('  scannedFiles differ');
  if (skippedDiffers) lines.push('  skippedFiles differ');
  return [...lines, ...formatGroups('only-js', onlyJs), ...formatGroups('only-native', onlyNative)];
}

function parseJson(text: string): EngineReport | null {
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}

function runEngine(projectDir: string, engine: string, command: string): EngineRun {
  const args = [CLI_PATH, command, '-p', projectDir, '--engine', engine, '--json', '--include-contextual'];
  const spawned = spawnSync(process.execPath, args, {
    cwd: LOADWISE_DIR,
    encoding: 'utf8',
    timeout: RUN_TIMEOUT_MS,
    maxBuffer: MAX_OUTPUT_BYTES,
  });
  return engineRunOf(engine, spawned);
}

function engineRunOf(
  engine: string,
  spawned: Pick<SpawnSyncReturns<string>, 'error' | 'status' | 'stdout' | 'stderr'>,
): EngineRun {
  const timedOut = spawned.error ? `${engine} engine: ${spawned.error.message}` : '';
  const stderrFirstLine = timedOut || (spawned.stderr ?? '').split(/\r?\n/).find((line) => line.trim()) || '';
  const exitCode = spawned.error ? NOT_COMPARABLE_EXIT_CODE : spawned.status;
  // A scan that skipped files exits 2 yet still prints its report; the report decides comparability.
  const result = spawned.error ? null : parseJson(spawned.stdout ?? '');
  return { exitCode, stderrFirstLine, result };
}

function defaultProjects(): string[] {
  const corpusDir = path.resolve(DEFAULT_CORPUS_DIR);
  const manifest: { repos: { name: string }[] } = parseJsonFile(MANIFEST_PATH);
  return manifest.repos.map((repo) => path.join(corpusDir, repo.name));
}

function main(argv: readonly string[]): number {
  const requireScannedFiles = argv[0] === REQUIRE_SCANNED_FILES_FLAG;
  const projectArgs = requireScannedFiles ? argv.slice(1) : argv;
  const projects = projectArgs.length > 0 ? projectArgs.map((project) => path.resolve(project)) : defaultProjects();
  let different = false;
  let incomplete = false;
  for (const project of projects) {
    for (const command of COMMANDS) {
      const [jsRun, nativeRun] = ENGINES.map((engine) => runEngine(project, engine, command));
      const comparison = compareRuns(jsRun, nativeRun, requireScannedFiles);
      console.log(formatComparison(`${project} (${command})`, comparison).join('\n'));
      if (comparison.kind === 'different') different = true;
      if (comparison.kind === 'not-comparable') incomplete = true;
    }
  }
  if (different) return FINDINGS_EXIT_CODE;
  if (incomplete) return NOT_COMPARABLE_EXIT_CODE;
  return 0;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename)
  process.exitCode = main(process.argv.slice(2));

export { compareRuns, engineRunOf };
