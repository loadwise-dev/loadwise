// Checks that automatic fixes are correct on small fixtures, next to the detection benchmark.
// Usage: node dist/scripts/fix-bench.js [--checkers perf,rel] [--rules rule-id,...] [--concurrency <n>]
// [--keep] [--json]
// Fixtures live in bench/fixes/<checker>/<rule-id>/ as positive.* (the fix must apply), negative.* (no
// finding, no edit) and edge.* (tricky but still correct) files, plus an optional tsconfig.json. A
// `.fixture` suffix after the extension keeps the build and linters off them. Each fixture is copied
// to a temporary project with an unrelated decoy file and run through the built CLI: `<checker> --include-contextual --json`,
// `fix --only <checker> --id <ids>`, then the same checks again. A positive or edge fixture must still
// parse, add no type error, lose its finding, add no finding, stay unchanged on a second fix, leave
// the decoy byte-identical and keep every line outside the applied hunks. A negative fixture must have
// no finding and an unchanged file. bench/fixes/coverage-exceptions.json lists the fixable rules
// without fixtures and may only shrink; bench/fixes/known-failures.json records failures that are
// reported but do not fail the run. Exit 1 on any failure, otherwise 0.

import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { parseArgs } from 'node:util';
import ts from 'typescript';
import { spawnCaptured } from './bounded-spawn.js';
import { countBy } from './count-delta.js';
import { newTypeErrors } from './fix-sweep-types.js';
import type { AppliedChange } from './fix-sweep-types.js';
import {
  accountFailures,
  changedOutsideRegions,
  coverageProblems,
  hasCoverageProblems,
  introducedFindings,
  parseFixtureName,
  projectFileName,
  qualified,
  requireCompletedScan,
  unknownSelectors,
} from './fix-bench-logic.js';
import type {
  FailureAccounting,
  FindingLocation,
  FixtureFailure,
  FixtureKind,
  KnownFailure,
  Property,
  RulesByChecker,
} from './fix-bench-logic.js';
import { PILLARS, fixRuleIds, registeredRules } from './scorecard.js';
import { packagePath } from '../lib/shared/package-root.js';
import { hasRequiredFindingFields, reportedSkipCount } from '../lib/shared/reporting/scan-response.js';
import { compareText } from '../lib/shared/system/compare-text.js';
import { isRecord } from '../lib/shared/system/is-record.js';
import { parseJsonFile } from '../lib/shared/system/read-json.js';
import { terminalSafe } from '../lib/shared/system/terminal-safe.js';

const CLI_PATH = packagePath('dist', 'bin', 'loadwise.js');
const FIXTURES_DIR = packagePath('bench', 'fixes');
const EXCEPTIONS_PATH = path.join(FIXTURES_DIR, 'coverage-exceptions.json');
const KNOWN_FAILURES_PATH = path.join(FIXTURES_DIR, 'known-failures.json');
const STEP_TIMEOUT_MS = 3 * 60 * 1000;
// Windows may briefly keep a handle open after the CLI exits.
const FIXTURE_CLEANUP = { recursive: true, force: true, maxRetries: 5 };
const DEFAULT_CONCURRENCY = 4;
const SOURCE_FILE = /\.[cm]?[jt]sx?$/;
const DEFAULT_TSCONFIG = {
  compilerOptions: {
    target: 'ES2022',
    module: 'ESNext',
    moduleResolution: 'Bundler',
    strict: true,
    allowJs: true,
    jsx: 'preserve',
    noEmit: true,
    skipLibCheck: true,
  },
  include: ['*.ts', '*.tsx', '*.js', '*.jsx', '*.mjs', '*.cjs'],
};
const PLACEHOLDER_FILE = 'placeholder.ts';
const DOCKERFILE_NAME = 'Dockerfile';
const RULE_COLUMN_WIDTH = 44;
const CELL_WIDTH = 10;

interface Fixture {
  checker: string;
  rule: string;
  kind: FixtureKind;
  /** The fixture's name in its rule folder. */
  name: string;
  extension: string;
  projectFile: string;
  sourcePath: string;
  tsconfigPath?: string;
}

/** A finding as `<checker> --json` and `loadwise fix --json` print it. */
interface ReportedFinding {
  id?: string;
  ruleId: string;
  file?: string;
  line?: number;
  fix?: { changes: { file: string; line: number; before: string; create?: boolean }[] };
}

interface FixReport {
  changedFiles: number;
  applied: ReportedFinding[];
  pendingReview?: ReportedFinding[];
  manual?: ReportedFinding[];
  notApplied?: (ReportedFinding & { reason?: string })[];
}

type Outcome = 'pass' | 'fail' | 'skip';

interface FixtureResult {
  rule: string;
  fixture: string;
  kind: FixtureKind;
  outcomes: Partial<Record<Property, Outcome>>;
  failures: FixtureFailure[];
  notes: string[];
  ms: number;
}

interface BenchOptions {
  checkers?: string;
  rules?: string;
  concurrency: number;
  keep: boolean;
  json: boolean;
}

function parseBenchArgs(argv: readonly string[]): BenchOptions {
  const { values } = parseArgs({
    args: [...argv],
    options: {
      checkers: { type: 'string' },
      rules: { type: 'string' },
      concurrency: { type: 'string' },
      keep: { type: 'boolean', default: false },
      json: { type: 'boolean', default: false },
    },
  });
  const concurrency = values.concurrency === undefined ? DEFAULT_CONCURRENCY : Number(values.concurrency);
  if (!Number.isSafeInteger(concurrency) || concurrency < 1)
    throw new Error('--concurrency must be a positive integer');
  for (const selector of ['checkers', 'rules'] as const) {
    if (values[selector]?.split(',').some((entry) => !entry.trim()))
      throw new Error(`--${selector} requires nonempty names`);
  }
  return { checkers: values.checkers, rules: values.rules, concurrency, keep: values.keep, json: values.json };
}

const splitList = (list: string | undefined): Set<string> | undefined =>
  list ? new Set(list.split(',').map((entry) => entry.trim())) : undefined;

/** The fixable rules per checker: registered rules with a fix builder, the source of the scorecard's Fix column. */
async function fixableRules(): Promise<Record<string, string[]>> {
  const registry = registeredRules();
  const fixable: Record<string, string[]> = {};
  for (const checker of Object.keys(PILLARS)) {
    const withFix = await fixRuleIds(checker);
    fixable[checker] = registry[checker].ruleIds.filter((rule) => withFix.has(rule)).sort(compareText);
  }
  return fixable;
}

function discoverFixtures(): Fixture[] {
  const fixtures: Fixture[] = [];
  for (const checker of Object.keys(PILLARS)) {
    const checkerDir = path.join(FIXTURES_DIR, checker);
    if (!fs.existsSync(checkerDir)) continue;
    for (const rule of fs.readdirSync(checkerDir).sort()) {
      const ruleDir = path.join(checkerDir, rule);
      if (!fs.statSync(ruleDir).isDirectory()) continue;
      const tsconfig = path.join(ruleDir, 'tsconfig.json');
      for (const name of fs.readdirSync(ruleDir).sort()) {
        const parsed = parseFixtureName(name);
        if (!parsed) continue;
        fixtures.push({
          checker,
          rule,
          kind: parsed.kind,
          name,
          extension: parsed.extension,
          projectFile: projectFileName(parsed.kind, parsed.extension),
          sourcePath: path.join(ruleDir, name),
          tsconfigPath: fs.existsSync(tsconfig) ? tsconfig : undefined,
        });
      }
    }
  }
  return fixtures;
}

function fixturesByChecker(fixtures: readonly Fixture[]): Record<string, string[]> {
  const grouped: Record<string, string[]> = {};
  for (const { checker, rule } of fixtures) {
    grouped[checker] ??= [];
    if (!grouped[checker].includes(rule)) grouped[checker].push(rule);
  }
  return grouped;
}

// The CLI may print an agent hint before the JSON document.
async function runCli<Report>(args: readonly string[], cwd: string): Promise<Report> {
  const label = `loadwise ${args.join(' ')}`;
  const { stdout, status } = await spawnCaptured(process.execPath, [CLI_PATH, ...args], cwd, label, {
    timeoutMs: STEP_TIMEOUT_MS,
  });
  requireCompletedScan(status, label);
  const start = stdout.search(/^\{/m);
  if (start === -1) throw new Error(`${label}: no JSON in output`);
  const report = JSON.parse(stdout.slice(start));
  if (args[0] === 'fix') assertCompletedFix(status, report);
  return report;
}

// A failed command or a preview can leave the fixture untouched, just like a successful no-op.
export function assertCompletedFix(status: number, report: unknown): void {
  if (
    status !== 0 ||
    !isRecord(report) ||
    report.dryRun !== false ||
    typeof report.changedFiles !== 'number' ||
    !Number.isSafeInteger(report.changedFiles) ||
    report.changedFiles < 0 ||
    !Array.isArray(report.applied) ||
    !report.applied.every(hasRequiredFindingFields) ||
    (report.changedFiles === 0) !== (report.applied.length === 0)
  )
    throw new Error(`Malformed or incomplete fix report (status ${status})`);
}

export function checkedFindings(report: unknown, rule: string): ReportedFinding[] {
  if (
    !isRecord(report) ||
    !Array.isArray(report.findings) ||
    !report.findings.every(hasRequiredFindingFields) ||
    typeof report.scannedFiles !== 'number' ||
    !Number.isSafeInteger(report.scannedFiles) ||
    report.scannedFiles < 1 ||
    reportedSkipCount(report.skippedFiles) !== 0
  )
    throw new Error(`Malformed or incomplete scan for ${rule}`);
  for (const rules of [report.skippedRules, report.partialRules]) {
    if (
      rules !== undefined &&
      (!Array.isArray(rules) || rules.some((entry) => typeof entry !== 'string' || entry === rule))
    )
      throw new Error(`Checker reported incomplete coverage for ${rule}`);
  }
  return report.findings;
}

// Review-only fixes can be attached to contextual findings. Use the same view
// before and after each edit so a confidence change cannot look like removal.
const checkFindings = async (fixture: Fixture, cwd: string): Promise<ReportedFinding[]> =>
  checkedFindings(await runCli([fixture.checker, '--include-contextual', '--json'], cwd), fixture.rule);

const fixById = (checker: string, ids: readonly string[], cwd: string): Promise<FixReport> =>
  runCli<FixReport>(['fix', '.', '--only', checker, '--id', ids.join(','), '--json'], cwd);

const fixRule = (checker: string, rule: string, cwd: string): Promise<FixReport> =>
  runCli<FixReport>(['fix', '.', '--only', checker, '--rule', rule, '--all', '--json'], cwd);

/** The top-level files of a project directory with their text. */
function snapshot(directory: string): Map<string, string> {
  const files = new Map<string, string>();
  for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
    if (entry.isFile()) files.set(entry.name, fs.readFileSync(path.join(directory, entry.name), 'utf8'));
  }
  return files;
}

const normalizedFile = (file: string | undefined): string => (file ?? '').split(path.sep).join('/');

function locations(findings: readonly ReportedFinding[], files: ReadonlyMap<string, string>): FindingLocation[] {
  return findings.map((finding) => ({
    rule: finding.ruleId,
    file: normalizedFile(finding.file),
    text: files.get(normalizedFile(finding.file))?.split('\n')[(finding.line ?? 1) - 1] ?? '',
  }));
}

function syntaxErrors(file: string, text: string): string[] {
  if (SOURCE_FILE.test(file)) {
    const { diagnostics } = ts.transpileModule(text, {
      fileName: file,
      reportDiagnostics: true,
      compilerOptions: { jsx: ts.JsxEmit.Preserve, allowJs: true },
    });
    return (diagnostics ?? []).map((diagnostic) => ts.flattenDiagnosticMessageText(diagnostic.messageText, '\n'));
  }
  if (file.endsWith('.json')) {
    try {
      JSON.parse(text);
    } catch (error) {
      return [error instanceof Error ? error.message : String(error)];
    }
  }
  return [];
}

const hasCheapParser = (file: string): boolean => SOURCE_FILE.test(file) || file.endsWith('.json');

function appliedChanges(report: FixReport, directory: string): AppliedChange[] {
  return report.applied.flatMap((finding) =>
    (finding.fix?.changes ?? []).map((change) => ({
      rule: finding.ruleId,
      file: path.resolve(directory, change.file),
      line: change.line,
      lineCount: change.create || change.before === '' ? 0 : change.before.split('\n').length,
    })),
  );
}

function changedFiles(before: ReadonlyMap<string, string>, after: ReadonlyMap<string, string>): string[] {
  return [...new Set([...before.keys(), ...after.keys()])].filter((name) => before.get(name) !== after.get(name));
}

function reasonsNotApplied(report: FixReport): string {
  const reasons = (report.notApplied ?? []).map((finding) => finding.reason ?? 'not applied');
  const pending = report.pendingReview?.length ?? 0;
  const manual = report.manual?.length ?? 0;
  return [...reasons, pending ? `${pending} pending review` : '', manual ? `${manual} manual` : '']
    .filter(Boolean)
    .join('; ');
}

/** A positive fixture of another rule of the same checker: an unrelated finding in another file. */
interface Decoy {
  rule: string;
  projectFile: string;
  sourcePath: string;
}

// A decoy is chosen once per candidate: its fixture must itself report a finding with a fix.
const decoyUsable = new Map<string, Promise<boolean>>();

async function reportsFixableFinding(candidate: Fixture): Promise<boolean> {
  const directory = fs.realpathSync.native(fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-fix-bench-decoy-')));
  try {
    writeProject(directory, candidate, undefined);
    const findings = await checkFindings(candidate, directory);
    return findings.some((finding) => finding.ruleId === candidate.rule && finding.fix !== undefined);
  } finally {
    fs.rmSync(directory, FIXTURE_CLEANUP);
  }
}

async function pickDecoy(fixture: Fixture, all: readonly Fixture[]): Promise<Decoy | undefined> {
  const candidates = all.filter(
    (other) =>
      other.checker === fixture.checker &&
      other.rule !== fixture.rule &&
      other.kind === 'positive' &&
      other.projectFile !== DOCKERFILE_NAME,
  );
  for (const candidate of candidates) {
    const key = qualified(candidate.checker, candidate.rule);
    if (!decoyUsable.has(key)) decoyUsable.set(key, reportsFixableFinding(candidate));
    if (await decoyUsable.get(key)) {
      return { rule: candidate.rule, projectFile: `decoy.${candidate.extension}`, sourcePath: candidate.sourcePath };
    }
  }
  return undefined;
}

function writeProject(directory: string, fixture: Fixture, decoy: Decoy | undefined): void {
  fs.mkdirSync(directory, { recursive: true });
  fs.copyFileSync(fixture.sourcePath, path.join(directory, fixture.projectFile));
  const tsconfig = path.join(directory, 'tsconfig.json');
  if (fixture.tsconfigPath) fs.copyFileSync(fixture.tsconfigPath, tsconfig);
  else fs.writeFileSync(tsconfig, JSON.stringify(DEFAULT_TSCONFIG));
  // Fixtures exercise rules the strict default hides, so every detection, fix and recheck sees the same settings.
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), JSON.stringify({ showUnprovenRules: true }));
  // A tsconfig.json that includes no file makes the checkers refuse to run, as it does for a markup-only fixture.
  fs.writeFileSync(path.join(directory, PLACEHOLDER_FILE), 'export {};\n');
  if (decoy && fixture.kind !== 'negative') {
    fs.copyFileSync(decoy.sourcePath, path.join(directory, decoy.projectFile));
  }
}

async function runFixture(fixture: Fixture, all: readonly Fixture[], keep: boolean): Promise<FixtureResult> {
  const started = performance.now();
  const result: FixtureResult = {
    rule: qualified(fixture.checker, fixture.rule),
    fixture: fixture.name,
    kind: fixture.kind,
    outcomes: {},
    failures: [],
    notes: [],
    ms: 0,
  };
  const record = (property: Property, ok: boolean, detail = '') => {
    result.outcomes[property] = ok ? 'pass' : 'fail';
    if (!ok) result.failures.push({ rule: result.rule, fixture: fixture.name, property, detail });
  };
  const skip = (property: Property, note: string) => {
    result.outcomes[property] = 'skip';
    result.notes.push(`${property}: ${note}`);
  };
  const root = fs.realpathSync.native(fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-fix-bench-')));
  const originalRoot = path.join(root, 'original');
  const projectRoot = path.join(root, 'project');
  try {
    const decoy = await pickDecoy(fixture, all);
    writeProject(projectRoot, fixture, decoy);
    writeProject(originalRoot, fixture, decoy);
    if (fixture.kind === 'negative') await checkNegative(fixture, projectRoot, record);
    else await checkApplied(fixture, decoy, { projectRoot, originalRoot, record, skip });
  } catch (error) {
    result.failures.push({
      rule: result.rule,
      fixture: fixture.name,
      property: 'runError',
      detail: `run error: ${error instanceof Error ? error.message.slice(0, 300) : String(error)}`,
    });
  } finally {
    if (keep) result.notes.push(`kept ${root}`);
    else fs.rmSync(root, FIXTURE_CLEANUP);
  }
  result.ms = Math.round(performance.now() - started);
  return result;
}

type Recorder = (property: Property, ok: boolean, detail?: string) => void;

async function checkNegative(fixture: Fixture, projectRoot: string, record: Recorder): Promise<void> {
  const original = snapshot(projectRoot);
  const findings = (await checkFindings(fixture, projectRoot)).filter((finding) => finding.ruleId === fixture.rule);
  record('noFinding', findings.length === 0, `${findings.length} finding(s), first at line ${findings[0]?.line}`);
  const report = await fixRule(fixture.checker, fixture.rule, projectRoot);
  const edited = changedFiles(original, snapshot(projectRoot));
  record(
    'noEdit',
    report.changedFiles === 0 && edited.length === 0,
    `reported ${report.changedFiles} changes, edited ${edited.join(', ')}`,
  );
}

interface AppliedContext {
  projectRoot: string;
  originalRoot: string;
  record: Recorder;
  skip: (property: Property, note: string) => void;
}

// Properties run in order: parse, types, target gone, no new findings, idempotent, scope, untouched.
async function checkApplied(
  fixture: Fixture,
  decoy: Decoy | undefined,
  { projectRoot, originalRoot, record, skip }: AppliedContext,
): Promise<void> {
  const original = snapshot(projectRoot);
  const beforeFindings = await checkFindings(fixture, projectRoot);
  const targets = beforeFindings.filter(
    (finding) => finding.ruleId === fixture.rule && normalizedFile(finding.file) === fixture.projectFile,
  );
  const ids = targets.flatMap((finding) => (finding.id ? [finding.id] : []));
  if (ids.length === 0) {
    record('targetGone', false, `${fixture.rule} reports no finding in ${fixture.projectFile}`);
    return;
  }
  const report = await fixById(fixture.checker, ids, projectRoot);
  const fixed = snapshot(projectRoot);
  const changes = appliedChanges(report, projectRoot);
  const edited = changedFiles(original, fixed);
  if (report.applied.length === 0 || !edited.includes(fixture.projectFile)) {
    record('targetGone', false, `fix not applied: ${reasonsNotApplied(report) || 'no edit'}`);
    return;
  }

  const syntax = edited.flatMap((file) =>
    hasCheapParser(file) ? syntaxErrors(file, fixed.get(file) ?? '').map((message) => `${file}: ${message}`) : [],
  );
  if (!edited.some(hasCheapParser)) skip('parses', `no cheap parser for ${fixture.projectFile}`);
  else record('parses', syntax.length === 0, syntax.slice(0, 2).join('; '));

  if (SOURCE_FILE.test(fixture.projectFile)) {
    const types = newTypeErrors(projectRoot, changes, (file) => {
      const candidate = path.join(originalRoot, path.relative(projectRoot, file));
      return fs.existsSync(candidate) ? candidate : undefined;
    });
    record(
      'types',
      types.newErrors.length === 0,
      types.newErrors
        .slice(0, 2)
        .map((error) => `${error.file}:${error.line} TS${error.code} ${error.message}`)
        .join('; '),
    );
    for (const note of [...types.notes, ...types.incomplete]) skip('types', note);
  } else skip('types', 'not a TypeScript or JavaScript file');

  const afterFindings = await checkFindings(fixture, projectRoot);
  const remaining = afterFindings.filter(
    (finding) => finding.ruleId === fixture.rule && normalizedFile(finding.file) === fixture.projectFile,
  );
  record(
    'targetGone',
    remaining.length === 0,
    `${remaining.length} finding(s) remain, first at line ${remaining[0]?.line}`,
  );
  const introduced = introducedFindings(locations(beforeFindings, original), locations(afterFindings, fixed));
  record('noNewFindings', introduced.length === 0, introduced.slice(0, 2).join('; '));

  const second = await fixRule(fixture.checker, fixture.rule, projectRoot);
  const secondEdit = changedFiles(fixed, snapshot(projectRoot));
  record(
    'idempotent',
    second.changedFiles === 0 && secondEdit.length === 0,
    `second run reported ${second.changedFiles} changes, edited ${secondEdit.join(', ')}`,
  );

  const decoyEdited = decoy !== undefined && edited.includes(decoy.projectFile);
  if (!decoy) skip('scope', 'no other rule of this checker has a positive fixture to use as a decoy');
  else if (!beforeFindings.some((finding) => normalizedFile(finding.file) === decoy.projectFile))
    skip('scope', `decoy ${decoy.projectFile} has no finding, so the check would prove nothing`);
  else record('scope', !decoyEdited, `${decoy.projectFile} was edited`);

  const outside = edited
    .filter((file) => file !== decoy?.projectFile)
    .flatMap((file) => {
      const fileRanges = changes.filter((change) => path.basename(change.file) === file);
      if (fileRanges.length === 0) return [`${file} edited without a reported change`];
      const lines = changedOutsideRegions(original.get(file) ?? '', fixed.get(file) ?? '', fileRanges);
      return lines.length ? [`${file} original line(s) ${lines.slice(0, 5).join(', ')} changed outside the hunk`] : [];
    });
  record('untouched', outside.length === 0, outside.join('; '));
}

async function runAll(fixtures: readonly Fixture[], all: readonly Fixture[], options: BenchOptions) {
  const results: FixtureResult[] = [];
  let next = 0;
  const worker = async () => {
    while (next < fixtures.length) {
      const index = next++;
      results[index] = await runFixture(fixtures[index], all, options.keep);
    }
  };
  await Promise.all(Array.from({ length: Math.min(options.concurrency, fixtures.length) }, worker));
  return results;
}

function cellFor(results: readonly FixtureResult[], kind: FixtureKind, accounting: FailureAccounting): string {
  const ofKind = results.filter((result) => result.kind === kind);
  if (ofKind.length === 0) return '-';
  const failed = ofKind.filter((result) => result.failures.length > 0);
  if (failed.length === 0) return `ok ${ofKind.length}`;
  const unexpected = failed.filter((result) =>
    accounting.unexpected.some((failure) => failure.rule === result.rule && failure.fixture === result.fixture),
  );
  return unexpected.length > 0
    ? `FAIL ${unexpected.length}/${ofKind.length}`
    : `known ${failed.length}/${ofKind.length}`;
}

function formatTable(results: readonly FixtureResult[], accounting: FailureAccounting): string {
  const row = (rule: string, cells: readonly string[]) =>
    rule.padEnd(RULE_COLUMN_WIDTH) + cells.map((cell) => cell.padStart(CELL_WIDTH)).join('');
  const lines = [row('rule', ['positive', 'negative', 'edge', 'ms'])];
  const byRule = new Map<string, FixtureResult[]>();
  for (const result of results) byRule.set(result.rule, [...(byRule.get(result.rule) ?? []), result]);
  for (const [rule, ruleResults] of [...byRule].sort(([left], [right]) => left.localeCompare(right))) {
    const ms = ruleResults.reduce((total, result) => total + result.ms, 0);
    lines.push(
      row(rule, [
        cellFor(ruleResults, 'positive', accounting),
        cellFor(ruleResults, 'negative', accounting),
        cellFor(ruleResults, 'edge', accounting),
        String(ms),
      ]),
    );
  }
  return lines.join('\n');
}

function formatProblems(accounting: FailureAccounting, problems: ReturnType<typeof coverageProblems>): string[] {
  const lines: string[] = [];
  for (const failure of accounting.unexpected) {
    lines.push(`FAIL ${failure.rule}/${failure.fixture} [${failure.property}] ${failure.detail}`);
  }
  for (const failure of accounting.known) {
    lines.push(`known failure ${failure.rule}/${failure.fixture} [${failure.property}] ${failure.detail}`);
  }
  for (const known of accounting.stale) {
    lines.push(`STALE known failure ${known.rule}/${known.fixture} [${known.property}]: it passes now, remove it`);
  }
  for (const rule of problems.missing)
    lines.push(`MISSING fixtures for fixable rule ${rule} (add them or list it in coverage-exceptions.json)`);
  for (const rule of problems.stale)
    lines.push(`STALE coverage exception ${rule}: it has fixtures now, remove it from coverage-exceptions.json`);
  for (const rule of problems.unknown) lines.push(`UNKNOWN coverage exception ${rule}: not a fixable rule`);
  for (const rule of problems.orphaned) lines.push(`ORPHANED fixtures for ${rule}: not a fixable rule`);
  return lines;
}

async function main(argv: readonly string[]): Promise<number> {
  let options: BenchOptions;
  try {
    options = parseBenchArgs(argv);
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    return 1;
  }
  const all = discoverFixtures();
  const checkers = splitList(options.checkers);
  const rules = splitList(options.rules);
  const fixable = await fixableRules();
  const unknown = unknownSelectors({ checkers, rules }, Object.keys(PILLARS), [
    ...Object.values(fixable).flat(),
    ...all.map((fixture) => fixture.rule),
  ]);
  if (unknown.length > 0) {
    console.error(`Unknown selector: ${unknown.join(', ')}`);
    return 1;
  }
  const selected = all.filter(
    (fixture) => (!checkers || checkers.has(fixture.checker)) && (!rules || rules.has(fixture.rule)),
  );
  if (!selected.length) {
    console.error('No fixtures match the selected checkers and rules.');
    return 1;
  }
  const exceptions = fs.existsSync(EXCEPTIONS_PATH) ? parseJsonFile<RulesByChecker>(EXCEPTIONS_PATH) : {};
  const knownFailures = fs.existsSync(KNOWN_FAILURES_PATH) ? parseJsonFile<KnownFailure[]>(KNOWN_FAILURES_PATH) : [];
  const problems = coverageProblems(fixable, fixturesByChecker(all), exceptions);

  const results = await runAll(selected, all, options);
  const ran = new Set(results.map((result) => `${result.rule}/${result.fixture}`));
  const accounting = accountFailures(
    results.flatMap((result) => result.failures),
    knownFailures,
    ran,
  );
  const messages = formatProblems(accounting, problems);
  const failed = accounting.unexpected.length > 0 || accounting.stale.length > 0 || hasCoverageProblems(problems);
  if (options.json) {
    console.log(JSON.stringify({ ok: !failed, results, accounting, coverage: problems }, null, 2));
  } else {
    console.log(formatTable(results, accounting));
    const total = results.length;
    const counts = countBy(results, (result) => (result.failures.length ? 'failing' : 'passing'));
    console.log(`\n${total} fixtures: ${counts.get('passing') ?? 0} passing, ${counts.get('failing') ?? 0} failing`);
    // Failure details and notes carry fixture names and scanner text, which may hold terminal control sequences.
    if (messages.length) console.log(`\n${terminalSafe(messages.join('\n'))}`);
    for (const result of results.filter((entry) => entry.notes.length > 0)) {
      console.log(terminalSafe(`note ${result.rule}/${result.fixture}: ${result.notes.join('; ')}`));
    }
  }
  return failed ? 1 : 0;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename)
  main(process.argv.slice(2))
    .then((code) => {
      process.exitCode = code;
    })
    .catch((error: unknown) => {
      console.error((error instanceof Error ? error.message : String(error)).replaceAll(/[\r\n]+/g, ' '));
      process.exitCode = 1;
    });

export { discoverFixtures, fixableRules, parseBenchArgs, formatTable, main };
