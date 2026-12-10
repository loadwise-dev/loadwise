// Scores loadwise against the hand-labelled corpus in bench/corpus and fails on regressions.
// Usage: node dist/scripts/score-corpus.js [--from <dir>] [--loadwise <dir>] [--corpus <dir>] [--repos
// a,b]
//        [--rules a,b] [--concurrency n] [--heavy-concurrency n] [--min-precision <0..1>] [--write-scores]
//        [--json] [--scorecard]
// --rules scans only the repositories with labels for those rules (`rule` or `pillar/rule`), with only
// their checkers, and reports only those rules: a quick check while changing a detector.
// Scans run in parallel, up to 4 at once by default; lower --concurrency when memory is short. The
// largest repositories then run one at a time; --heavy-concurrency n runs them n at a time alongside
// the others instead, which is faster but holds more scans in memory at once.
// Each scanned repo and pillar reports its wall time (text table, or `timings` with --json); with
// parallel scans the times include contention, so use --concurrency 1 to compare them.
// --scorecard needs no scan: it reads the label files and bench/corpus/scores.json and writes
// scorecard.md.

import fs from 'node:fs';
import path from 'node:path';
import os from 'node:os';
import { createHash } from 'node:crypto';
import { spawnSync } from 'node:child_process';
import {
  HEAVY_REPOS,
  parseCombinedScan,
  parseScan,
  partitionRepos,
  readFromDirectory,
  runLoadwiseCombinedAsync,
  runLoadwisePillarAsync,
  runTiered,
  STANDALONE_RELIABILITY_RULE,
} from './score-corpus-runner.js';
import type { CorpusRepo, ScoredFinding, UnitOutput } from './score-corpus-runner.js';
import { packagePath, packageRoot } from '../lib/shared/package-root.js';
import { parseJsonFile } from '../lib/shared/system/read-json.js';
import {
  PILLARS,
  registeredRules,
  fixRuleIds,
  buildScorecard,
  formatScorecard,
  formatScorecardFile,
} from './scorecard.js';
import type { LabelCounts } from './scorecard.js';
import { normalizeSlashes } from '../lib/shared/system/posix-path.js';
import { crossFileRules, partiallyCheckedRules } from '../lib/maintainability/rule-ids.js';
import { parseArgs } from './score-corpus-args.js';
import type { ScoreOptions } from './score-corpus-args.js';
import { completedTimings, findSlowdowns, formatTimings, timingBaseline } from './score-corpus-timings.js';
import { pickRules, selectRuleTargets } from './score-corpus-rules.js';
import type { RuleTargets } from './score-corpus-rules.js';
import type { TimingBaseline, UnitTiming } from './score-corpus-timings.js';

const CORPUS_DIR = packagePath('bench', 'corpus');
const MANIFEST_PATH = path.join(CORPUS_DIR, 'manifest.json');
const LABELS_DIR = path.join(CORPUS_DIR, 'labels');
const SCORES_PATH = path.join(CORPUS_DIR, 'scores.json');
const SCORECARD_PATH = path.join(CORPUS_DIR, 'scorecard.md');
const FLOOR_EXCEPTIONS_PATH = path.join(CORPUS_DIR, 'precision-floor-exceptions.json');
const PRECISION_FLOOR = 0.8;
const MINIMUM_LABELS_FOR_FLOOR = 10;
const GIT_TIMEOUT_MS = 30 * 1000;
const CORPUS_PATH_MARKER = 'loadwise-corpus/';
const RULE_COLUMN_WIDTH = 52;
const NUMBER_COLUMN_WIDTH = 6;
const unscorablePartialMaintRules = new Set([...crossFileRules, ...partiallyCheckedRules]);

/** One hand-labelled finding in bench/corpus/labels. */
interface Label {
  pillar: string;
  ruleId: string;
  file: string;
  line: number;
  verdict: string;
  note: string;
}

/** One scanned repo and pillar. */
interface ScanUnit {
  repo: string;
  pillar: string;
  findings: ScoredFinding[];
  resolveFile?: (file: string) => string | undefined;
  unparsedFiles?: ReadonlySet<string>;
  standaloneOnly?: boolean;
}

interface RuleStats {
  tp: number;
  fp: number;
  missed: number;
  unlabelled: number;
  findings: number;
  contextual: number;
  precision: number | null;
  recall: number | null;
}

type StatsByRule = Record<string, RuleStats>;

interface LabelResult {
  key: string;
  repo: string;
  label: Label;
  present: boolean;
}

interface ScoreResult {
  rules: StatsByRule;
  labelResults: LabelResult[];
}

/** bench/corpus/scores.json. */
interface StoredScores {
  scanned?: string[];
  partial?: Record<string, string[]>;
  partialStandalone?: string[];
  rules: StatsByRule;
  labels?: Record<string, boolean>;
  labelDigest?: string;
  timings?: TimingBaseline;
}

interface CountDelta {
  rule: string;
  before: number;
  after: number;
  delta: number;
}

// Findings carry paths relative to the scan's working directory; labels are relative to the repo
// root.
function normalizeFile(file: string, repo: string): string {
  const slashed = normalizeSlashes(file);
  const marker = `${CORPUS_PATH_MARKER}${repo}/`;
  const markerIndex = slashed.indexOf(marker);
  return markerIndex === -1 ? slashed : slashed.slice(markerIndex + marker.length);
}

function isRepositoryFile(file: string): boolean {
  return Boolean(
    file.trim() &&
    !file.includes('\0') &&
    !path.win32.isAbsolute(file) &&
    !/^[a-z]:/i.test(file) &&
    file.split('/').every((part) => part && part !== '.' && part !== '..'),
  );
}

function resolveUnitFile(
  file: string,
  repo: string,
  pillar: string,
  workingDir: string,
  repoDir: string,
  replay: boolean,
) {
  const slashed = normalizeSlashes(file);
  // Maintainability emits repo-relative paths. Reliability uses the child process working directory.
  if (pillar === 'maint' && isRepositoryFile(slashed)) return slashed;
  const flavor = path.posix.isAbsolute(workingDir) ? path.posix : path.win32;
  const relative = normalizeSlashes(flavor.relative(repoDir, flavor.resolve(workingDir, slashed)));
  if (isRepositoryFile(relative)) return relative;
  if (replay) {
    // Historical reports were portable when their paths contained the default corpus folder.
    const legacy = normalizeFile(slashed, repo);
    if (isRepositoryFile(legacy)) return legacy;
  }
}

function coversRule(pillar: string, ruleId: string, partial: boolean, standaloneOnly?: boolean): boolean {
  if (standaloneOnly) return ruleId === STANDALONE_RELIABILITY_RULE;
  return !(partial && pillar === 'maint' && unscorablePartialMaintRules.has(ruleId));
}

const locationKey = ({ ruleId, file, line }: Pick<ScoredFinding, 'ruleId' | 'file' | 'line'>): string =>
  `${ruleId}\0${file}\0${line}`;
const ruleKey = (pillar: string, ruleId: string): string => `${pillar}/${ruleId}`;
const labelKey = (repo: string, label: Label): string =>
  `${repo} ${label.pillar}/${label.ruleId} ${label.file}:${label.line}`;

function emptyRuleStats(): RuleStats {
  return { tp: 0, fp: 0, missed: 0, unlabelled: 0, findings: 0, contextual: 0, precision: null, recall: null };
}

function ratio(numerator: number, denominator: number): number | null {
  return denominator === 0 ? null : Number((numerator / denominator).toFixed(4));
}

// A unit is one scanned repo and pillar: { repo, pillar, findings: [{ ruleId, file, line,
// contextualReason }] }. A "missed" label that is now reported counts as a TP; a "tp" label that
// vanished counts against recall.
function scoreUnits(units: readonly ScanUnit[], labelsByRepo: Record<string, Label[]>): ScoreResult {
  const rules: StatsByRule = {};
  const labelResults: LabelResult[] = [];
  const statsFor = (pillar: string, ruleId: string) => (rules[ruleKey(pillar, ruleId)] ??= emptyRuleStats());

  for (const unit of units) {
    const ruleCovered = (ruleId: string) =>
      coversRule(unit.pillar, ruleId, Boolean(unit.unparsedFiles), unit.standaloneOnly);
    const labels = (labelsByRepo[unit.repo] ?? []).filter(
      (label) => label.pillar === unit.pillar && !unit.unparsedFiles?.has(label.file) && ruleCovered(label.ruleId),
    );
    const labelledKeys = new Set(labels.map(locationKey));
    const defaultKeys = new Set<string>();

    for (const finding of unit.findings) {
      if (!ruleCovered(finding.ruleId)) continue;
      const resolved = unit.resolveFile?.(finding.file);
      if (resolved && unit.unparsedFiles?.has(resolved)) continue;
      const stats = statsFor(unit.pillar, finding.ruleId);
      if (finding.contextualReason) {
        stats.contextual++;
        continue;
      }
      stats.findings++;
      const file = resolved ?? (unit.resolveFile ? finding.file : normalizeFile(finding.file, unit.repo));
      const key = locationKey({ ...finding, file });
      defaultKeys.add(key);
      if (!labelledKeys.has(key)) stats.unlabelled++;
    }

    for (const label of labels) {
      const present = defaultKeys.has(locationKey(label));
      const stats = statsFor(unit.pillar, label.ruleId);
      if (label.verdict === 'fp') {
        if (present) stats.fp++;
      } else if (present) {
        stats.tp++;
      } else {
        stats.missed++;
      }
      labelResults.push({ key: labelKey(unit.repo, label), repo: unit.repo, label, present });
    }
  }

  for (const stats of Object.values(rules)) {
    stats.precision = ratio(stats.tp, stats.tp + stats.fp);
    stats.recall = ratio(stats.tp, stats.tp + stats.missed);
  }
  return { rules, labelResults };
}

function labelText({ repo, label }: Pick<LabelResult, 'repo' | 'label'>): string {
  return `${repo} ${label.pillar}/${label.ruleId} ${label.file}:${label.line} [${label.verdict}] ${label.note}`;
}

// Many labelled FPs are still reported today, so a label only regresses against its state in the
// baseline.
function findRegressions(
  current: ScoreResult,
  baseline: Pick<StoredScores, 'rules' | 'labels'>,
  { compareMetrics }: { compareMetrics: boolean },
): string[] {
  const regressions: string[] = [];
  for (const result of current.labelResults) {
    const wasPresent = baseline.labels?.[result.key];
    if (wasPresent === undefined) continue;
    if (result.label.verdict !== 'fp' && wasPresent && !result.present) {
      regressions.push(`labelled TP disappeared: ${labelText(result)}`);
    }
    if (result.label.verdict === 'fp' && !wasPresent && result.present) {
      regressions.push(`labelled FP reappeared: ${labelText(result)}`);
    }
  }
  if (!compareMetrics) return regressions;

  for (const [key, before] of Object.entries(baseline.rules)) {
    const after = current.rules[key] ?? emptyRuleStats();
    for (const metric of ['precision', 'recall'] as const) {
      const beforeValue = before[metric];
      if (beforeValue === null || beforeValue === undefined) continue;
      const afterValue = after[metric] ?? 0;
      if (afterValue < beforeValue) regressions.push(`${key} ${metric} dropped ${beforeValue} -> ${afterValue}`);
    }
  }
  return regressions;
}

function labelStates(labelResults: readonly LabelResult[]): Record<string, boolean> {
  return Object.fromEntries(labelResults.map((result) => [result.key, result.present]));
}

function countDeltas(current: Pick<ScoreResult, 'rules'>, baseline: Pick<StoredScores, 'rules'>): CountDelta[] {
  const deltas: CountDelta[] = [];
  const keys = new Set([...Object.keys(current.rules), ...Object.keys(baseline.rules)]);
  for (const key of [...keys].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))) {
    const before = baseline.rules[key]?.findings ?? 0;
    const after = current.rules[key]?.findings ?? 0;
    if (before !== after) deltas.push({ rule: key, before, after, delta: after - before });
  }
  return deltas;
}

function readLabels(repoNames: readonly string[]): Record<string, Label[]> {
  const labelsByRepo: Record<string, Label[]> = {};
  for (const repo of repoNames) {
    const file = path.join(LABELS_DIR, `${repo}.json`);
    labelsByRepo[repo] = fs.existsSync(file) ? parseJsonFile<Label[]>(file) : [];
  }
  return labelsByRepo;
}

function gitHead(repoDir: string): string | null {
  const result = spawnSync('git', ['-C', repoDir, 'rev-parse', 'HEAD'], { encoding: 'utf8', timeout: GIT_TIMEOUT_MS });
  return result.status === 0 ? result.stdout.trim() : null;
}

async function collectUnits(
  options: ScoreOptions,
  repos: readonly CorpusRepo[],
  pillars: readonly string[] = Object.keys(PILLARS),
  heavyConcurrency?: number,
): Promise<{
  units: ScanUnit[];
  skipped: string[];
  timings: UnitTiming[];
  schedule: string;
  allReposScheduled: boolean;
}> {
  const loadwiseDir = path.resolve(options.loadwise ?? packageRoot);
  const corpusDir = path.resolve(options.corpus ?? path.join(loadwiseDir, '..', 'loadwise-corpus'));
  const concurrency = Math.max(1, Number(options.concurrency) || Math.min(4, os.cpus().length || 2));
  const schedule = `concurrency ${concurrency}, heavy ${heavyConcurrency ?? 'after the others'}`;
  const saveReportsDir = options['save-reports'] ? path.resolve(options['save-reports']) : undefined;
  const units: ScanUnit[] = [];
  const skipped: string[] = [];
  const eligible: CorpusRepo[] = [];
  for (const repo of repos) {
    const repoDir = path.join(corpusDir, repo.name);
    const head = options.from ? repo.commit : gitHead(repoDir);
    if (head !== repo.commit) {
      skipped.push(`${repo.name}: HEAD ${head ?? 'unavailable'} differs from pin ${repo.commit}`);
      continue;
    }
    eligible.push(repo);
  }
  const outputs: UnitOutput[] = [];
  const timings: UnitTiming[] = [];

  if (options.from) {
    const fromDir = path.resolve(options.from);
    for (const { name } of eligible) {
      for (const pillar of pillars) {
        outputs.push({ name, pillar, scan: readFromDirectory(fromDir, name, pillar) });
      }
    }
  } else if (options['per-pillar']) {
    const { light, heavy } = partitionRepos(eligible);
    const runPillar = (name: string, pillar: string) =>
      runLoadwisePillarAsync({
        loadwiseDir,
        repoDir: path.join(corpusDir, name),
        repoName: name,
        pillar,
        saveReportsDir,
      });
    const lightTasks = light.flatMap(({ name }) =>
      pillars.map((pillar) => async () => [await runPillar(name, pillar)]),
    );
    const heavyTasks = heavy.map(({ name }) => async () => {
      const scans = [];
      for (const pillar of pillars) scans.push(await runPillar(name, pillar));
      return scans;
    });
    const settled = await runTiered(lightTasks, heavyTasks, concurrency, heavyConcurrency);
    for (const { output, timing } of settled.flat()) {
      outputs.push(output);
      timings.push(timing);
    }
  } else {
    const { light, heavy } = partitionRepos(eligible);
    const makeCombinedTasks = (list: readonly CorpusRepo[]) =>
      list.map(
        ({ name }) =>
          () =>
            runLoadwiseCombinedAsync({
              loadwiseDir,
              repoDir: path.join(corpusDir, name),
              repoName: name,
              saveReportsDir,
              pillars,
            }),
      );
    const settled = await runTiered(makeCombinedTasks(light), makeCombinedTasks(heavy), concurrency, heavyConcurrency);
    for (const { outputs: repoOutputs, timing } of settled) {
      outputs.push(...repoOutputs);
      timings.push(timing);
    }
  }

  for (const { name, pillar, scan } of outputs) {
    if (!scan || scan.incompleteReason) {
      skipped.push(`${name}.${pillar}: ${scan?.incompleteReason ?? 'no scan output'}`);
      continue;
    }
    const unit: ScanUnit = { repo: name, pillar, findings: scan.findings };
    if (!scan.unparsedFiles) {
      units.push(unit);
      continue;
    }
    const workingDir = scan.savedPaths?.workingDir ?? loadwiseDir;
    const repoDir = scan.savedPaths?.repoDir ?? path.join(corpusDir, name);
    const resolveFile = (file: string) =>
      resolveUnitFile(file, name, pillar, workingDir, repoDir, Boolean(options.from && !scan.savedPaths));
    const unparsed = scan.unparsedFiles.map(resolveFile);
    if (!unparsed.every((file) => file !== undefined)) {
      skipped.push(`${name}.${pillar}: incomplete scan (cannot identify every skipped file in the repository)`);
      continue;
    }
    const unparsedFiles = new Set(unparsed);
    if (
      scan.standaloneOnly &&
      !scan.findings.some(({ file, ruleId }) => {
        const resolved = resolveFile(file);
        return ruleId === STANDALONE_RELIABILITY_RULE && resolved && !unparsedFiles.has(resolved);
      })
    ) {
      skipped.push(`${name}.${pillar}: incomplete scan (cannot verify a completed standalone finding)`);
      continue;
    }
    units.push({ ...unit, resolveFile, unparsedFiles, standaloneOnly: scan.standaloneOnly });
  }
  return { units, skipped, timings, schedule, allReposScheduled: eligible.length === repos.length };
}

function formatRuleTable(rules: StatsByRule): string {
  const percent = (value: number | null) => (value === null ? '-' : `${(value * 100).toFixed(0)}%`);
  const columns = ['TP', 'FP', 'miss', 'unlab', 'ctx', 'prec', 'rec'];
  const line = (name: string, cells: readonly (string | number)[]) =>
    name.padEnd(RULE_COLUMN_WIDTH) + cells.map((cell) => String(cell).padStart(NUMBER_COLUMN_WIDTH)).join('');
  const rows = Object.keys(rules)
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
    .map((key) => {
      const stats = rules[key];
      const { tp, fp, missed, unlabelled, contextual, precision, recall } = stats;
      return line(key, [tp, fp, missed, unlabelled, contextual, percent(precision), percent(recall)]);
    });
  return [line('rule', columns), ...rows].join('\n');
}

function countLabels(labels: readonly Label[]): Record<string, LabelCounts> {
  const counts: Record<string, LabelCounts> = {};
  for (const { pillar, ruleId, verdict } of labels) {
    const entry = (counts[ruleKey(pillar, ruleId)] ??= { tp: 0, fp: 0, missed: 0 });
    if (verdict === 'tp' || verdict === 'fp' || verdict === 'missed') entry[verdict]++;
  }
  return counts;
}

function computeLabelDigest(labelsByRepo: Record<string, Label[]>, repoNames: readonly string[]): string {
  const entries = repoNames
    .flatMap((repo) => (labelsByRepo[repo] ?? []).map((entry) => `${labelKey(repo, entry)}:${entry.verdict}`))
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  return createHash('sha256').update(entries.join('\n')).digest('hex');
}

function findStaleLabelKeys(
  diskKeys: Iterable<string>,
  storedLabels: Readonly<Record<string, boolean>>,
): { missing: string[]; extra: string[] } {
  const onDisk = new Set(diskKeys);
  const inScores = new Set(Object.keys(storedLabels));
  const missing = [...onDisk].filter((key) => !inScores.has(key)).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  const extra = [...inScores].filter((key) => !onDisk.has(key)).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  return { missing, extra };
}

async function writeScorecard(): Promise<number> {
  const registry = registeredRules();
  const entries = await Promise.all(
    Object.keys(PILLARS).map(async (pillar) => [pillar, await fixRuleIds(pillar)] as const),
  );
  const fixIdsByPillar = Object.fromEntries(entries);
  const stored = parseJsonFile<StoredScores>(SCORES_PATH);
  const manifest = parseJsonFile<{ repos: CorpusRepo[] }>(MANIFEST_PATH);
  const repoNames = manifest.repos.map((repo) => repo.name);
  if (!stored.labels) {
    console.error(
      'Cannot write scorecard: scores.json has no label snapshot. Run npm run bench:corpus -- --write-scores first.',
    );
    return 1;
  }
  const labelsByRepo = readLabels(repoNames);
  // A unit left out of a partial run (--allow-partial) has no label states to compare.
  const scannedUnits = stored.scanned ? new Set(stored.scanned) : undefined;
  const standaloneUnits = new Set(stored.partialStandalone);
  const coveredLabels = repoNames.flatMap((repo) =>
    (labelsByRepo[repo] ?? [])
      .filter((entry) => {
        const unit = `${repo}.${entry.pillar}`;
        const skippedFiles = stored.partial?.[unit];
        return (
          (!scannedUnits || scannedUnits.has(unit)) &&
          !skippedFiles?.includes(entry.file) &&
          coversRule(entry.pillar, entry.ruleId, Boolean(skippedFiles), standaloneUnits.has(unit))
        );
      })
      .map((label) => ({ repo, label })),
  );
  const diskKeys = coveredLabels.map(({ repo, label }) => labelKey(repo, label));
  const { missing, extra } = findStaleLabelKeys(diskKeys, stored.labels);
  if (missing.length > 0 || extra.length > 0) {
    console.error(
      `Cannot write scorecard: scores.json labels are stale (${missing.length} missing, ${extra.length} extra vs bench/corpus/labels). Run npm run bench:corpus -- --write-scores first.`,
    );
    return 1;
  }
  if (stored.labelDigest && stored.labelDigest !== computeLabelDigest(labelsByRepo, repoNames)) {
    console.error(
      'Cannot write scorecard: scores.json label verdicts are stale vs bench/corpus/labels. Run npm run bench:corpus -- --write-scores first.',
    );
    return 1;
  }
  const scanned = stored.scanned ?? [];
  const scorecard = buildScorecard(
    registry,
    countLabels(coveredLabels.map(({ label }) => label)),
    stored.rules,
    fixIdsByPillar,
    scanned,
  );
  fs.writeFileSync(
    SCORECARD_PATH,
    formatScorecard(scorecard, {
      repoNames,
      scanned,
      partial: stored.partial,
      partialStandalone: stored.partialStandalone,
    }),
  );
  // The project's own Prettier aligns the tables, so a fresh scorecard passes `npm run
  // format:check`.
  formatScorecardFile(SCORECARD_PATH);
  console.log(`Wrote ${path.relative(process.cwd(), SCORECARD_PATH)}`);
  return 0;
}

// Only default-level findings are scored into tp/fp (contextual ones are counted separately), so
// the floor judges exactly the findings users see by default.
function findBelowFloor(rules: StatsByRule, exceptions: readonly { rule: string }[]): string[] {
  const excepted = new Set(exceptions.map((exception) => exception.rule));
  return Object.keys(rules)
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
    .filter((key) => {
      const { tp, fp, precision } = rules[key];
      return tp + fp >= MINIMUM_LABELS_FOR_FLOOR && (precision ?? 0) < PRECISION_FLOOR && !excepted.has(key);
    });
}

function readFloorExceptions(): { rule: string }[] {
  return fs.existsSync(FLOOR_EXCEPTIONS_PATH) ? parseJsonFile<{ rule: string }[]>(FLOOR_EXCEPTIONS_PATH) : [];
}

function parseMinPrecision(raw: string | boolean | undefined): number | undefined {
  if (raw === undefined) return undefined;
  if (typeof raw !== 'string' || !raw.trim()) {
    throw new Error('--min-precision must be a finite number in [0, 1].');
  }
  const value = Number(raw);
  if (!Number.isFinite(value) || value < 0 || value > 1) {
    throw new Error('--min-precision must be a finite number in [0, 1].');
  }
  return value;
}

function parseHeavyConcurrency(raw: string | undefined): number | undefined {
  if (raw === undefined) return;
  const count = Number(raw);
  if (!Number.isSafeInteger(count) || count <= 0) throw new Error('--heavy-concurrency must be a positive integer.');
  return count;
}

function readStoredTimings(): TimingBaseline | undefined {
  if (!fs.existsSync(SCORES_PATH)) return;
  try {
    return parseJsonFile<StoredScores | null>(SCORES_PATH)?.timings;
  } catch (error) {
    if (!(error instanceof SyntaxError)) throw error;
    console.error('The existing score snapshot is invalid JSON. Its timing baseline could not be retained.');
  }
}

function overallPrecision(rules: StatsByRule): number | null {
  let tp = 0;
  let fp = 0;
  for (const stats of Object.values(rules)) {
    tp += stats.tp;
    fp += stats.fp;
  }
  return ratio(tp, tp + fp);
}

function findBelowMinPrecision(rules: StatsByRule, minPrecision: number): string[] {
  const below = Object.keys(rules)
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
    .filter((key) => {
      const { precision } = rules[key];
      return precision !== null && precision < minPrecision;
    });
  const overall = overallPrecision(rules);
  if (overall !== null && overall < minPrecision) below.push('overall');
  return below;
}

function precisionGate(rules: StatsByRule, minimum: number | undefined) {
  const belowMinPrecision = minimum === undefined ? [] : findBelowMinPrecision(rules, minimum);
  const insufficientPrecisionEvidence = minimum !== undefined && overallPrecision(rules) === null;
  if (insufficientPrecisionEvidence)
    console.error('Insufficient evidence for --min-precision: no labelled TP or FP samples.');
  return { belowMinPrecision, insufficientPrecisionEvidence };
}

async function main(argv: readonly string[]): Promise<number> {
  let options: ScoreOptions;
  let minPrecision: number | undefined;
  let heavyConcurrency: number | undefined;
  try {
    options = parseArgs(argv);
    minPrecision = parseMinPrecision(options['min-precision']);
    heavyConcurrency = parseHeavyConcurrency(options['heavy-concurrency']);
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    return 1;
  }
  if (options.scorecard) return await writeScorecard();
  const manifest = parseJsonFile<{ repos: CorpusRepo[] }>(MANIFEST_PATH);
  const wanted = options.repos ? new Set(options.repos.split(',')) : null;
  const selectedRepos = manifest.repos.filter((repo) => !wanted || wanted.has(repo.name));
  const labelsByRepo = readLabels(selectedRepos.map((repo) => repo.name));
  let targets: RuleTargets | undefined;
  try {
    if (options.rules !== undefined && options['write-scores']) throw new Error('--rules cannot write scores.');
    if (options.rules !== undefined) targets = selectRuleTargets(options.rules, labelsByRepo);
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    return 1;
  }
  const repos = selectedRepos.filter((repo) => !targets || targets.repos.has(repo.name));
  const pillars = targets ? [...targets.pillars] : Object.keys(PILLARS);
  const { units, skipped, timings, schedule, allReposScheduled } = await collectUnits(
    options,
    repos,
    pillars,
    heavyConcurrency,
  );
  const scored = scoreUnits(units, labelsByRepo);
  // A targeted run reports only the requested rules; the other rules saw a fraction of the corpus.
  const requestedRules = targets?.ruleKeys;
  const current = requestedRules
    ? {
        rules: pickRules(scored.rules, requestedRules),
        labelResults: scored.labelResults.filter(({ label }) =>
          requestedRules.has(ruleKey(label.pillar, label.ruleId)),
        ),
      }
    : scored;
  const scoredRuleKeys = new Set(current.labelResults.map(({ label }) => ruleKey(label.pillar, label.ruleId)));
  const unscoredRules = [...(requestedRules ?? [])].filter((key) => !scoredRuleKeys.has(key));
  const unitsByName = new Map(units.map((unit) => [`${unit.repo}.${unit.pillar}`, unit]));
  const ordinal = (left: string, right: string) => (left < right ? -1 : left > right ? 1 : 0);
  const scanned = [...unitsByName.keys()].sort(ordinal);
  const partial = Object.fromEntries(
    scanned.flatMap((name) => {
      const files = unitsByName.get(name)?.unparsedFiles;
      return files ? [[name, [...files].sort(ordinal)]] : [];
    }),
  );
  const partialStandalone = scanned.filter((name) => unitsByName.get(name)?.standaloneOnly);
  const partialNotes = Object.entries(partial).map(([unit, files]) => {
    const scope = unit.endsWith('.maint')
      ? ' Cross-file rules are unmeasured.'
      : partialStandalone.includes(unit)
        ? ` Only ${STANDALONE_RELIABILITY_RULE} was measured.`
        : '';
    return `partial ${unit}: skipped files ${files.join(', ')}.${scope}`;
  });
  const completeUnits = new Set(scanned.filter((name) => !unitsByName.get(name)?.unparsedFiles));
  const comparableTimings =
    allReposScheduled && !wanted && !targets ? completedTimings(timings, completeUnits, pillars) : [];
  const { belowMinPrecision, insufficientPrecisionEvidence } = precisionGate(current.rules, minPrecision);
  const precisionFailed = insufficientPrecisionEvidence || belowMinPrecision.length > 0;

  if (options['write-scores']) {
    for (const note of skipped) console.error(`skipped ${note}`);
    for (const note of partialNotes) console.error(note);
    const expectedUnits = manifest.repos.length * Object.keys(PILLARS).length;
    if (!scanned.length || precisionFailed) {
      const reason = !scanned.length ? 'no corpus units were scanned' : 'the requested precision gate did not pass';
      console.error(`Cannot write scores: ${reason}.`);
      return 1;
    }
    if (
      (partialNotes.length > 0 || skipped.length > 0 || scanned.length < expectedUnits) &&
      !options['allow-partial']
    ) {
      const partialCount = partialNotes.length ? `, ${partialNotes.length} partial` : '';
      console.error(
        `Cannot write scores: partial scan (${scanned.length}/${expectedUnits} units scanned, ${skipped.length} skipped${partialCount}). Pass --allow-partial to override.`,
      );
      return 1;
    }
    const repoNames = manifest.repos.map((repo) => repo.name);
    const labelDigest = computeLabelDigest(wanted ? readLabels(repoNames) : labelsByRepo, repoNames);
    const storedTimings = readStoredTimings();
    const canReplaceTimingSchedule =
      !storedTimings || storedTimings.schedule === schedule || (skipped.length === 0 && partialNotes.length === 0);
    const timingBaselineToStore = timingBaseline(
      canReplaceTimingSchedule ? comparableTimings : [],
      schedule,
      storedTimings,
    );
    fs.writeFileSync(
      SCORES_PATH,
      `${JSON.stringify(
        {
          scanned,
          ...(partialNotes.length ? { partial } : {}),
          ...(partialStandalone.length ? { partialStandalone } : {}),
          rules: current.rules,
          labels: labelStates(current.labelResults),
          labelDigest,
          ...(timingBaselineToStore ? { timings: timingBaselineToStore } : {}),
        },
        null,
        2,
      )}\n`,
    );
    console.log(`Wrote ${path.relative(process.cwd(), SCORES_PATH)} (${Object.keys(current.rules).length} rules)`);
    return 0;
  }

  const baseline: StoredScores = fs.existsSync(SCORES_PATH)
    ? parseJsonFile<StoredScores>(SCORES_PATH)
    : { scanned: [], rules: {} };
  const sameFileCoverage =
    JSON.stringify(partial) === JSON.stringify(baseline.partial ?? {}) &&
    JSON.stringify(partialStandalone) === JSON.stringify(baseline.partialStandalone ?? []);
  const compareMetrics = sameFileCoverage && JSON.stringify(scanned) === JSON.stringify(baseline.scanned);
  const baselineRules = requestedRules ? pickRules(baseline.rules, requestedRules) : baseline.rules;
  const regressions = findRegressions(current, { ...baseline, rules: baselineRules }, { compareMetrics });
  // Finding counts from a few repositories say nothing against the full-corpus baseline.
  const deltas = targets || !sameFileCoverage ? [] : countDeltas(current, baseline);
  // Only a full run has every repository's timing to compare; slowdowns warn without failing the run.
  const timingNote =
    comparableTimings.length && baseline.timings && baseline.timings.schedule !== schedule
      ? `Timing comparison skipped because the baseline used ${baseline.timings.schedule} and this run used ${schedule}.`
      : undefined;
  const slowdowns = findSlowdowns(comparableTimings, baseline.timings, schedule);
  const belowFloor = findBelowFloor(current.rules, readFloorExceptions());
  const exitCode =
    regressions.length > 0 || belowFloor.length > 0 || precisionFailed || unscoredRules.length > 0 ? 1 : 0;

  if (options.json) {
    console.log(
      JSON.stringify(
        {
          scanned,
          partial,
          partialStandalone,
          skipped,
          timings,
          slowdowns,
          timingNote,
          unscoredRules,
          rules: current.rules,
          deltas,
          regressions,
          belowFloor,
          belowMinPrecision,
          insufficientPrecisionEvidence,
        },
        null,
        2,
      ),
    );
    return exitCode;
  }
  console.log(formatRuleTable(current.rules));
  if (timings.length > 0) console.log(formatTimings(timings));
  if (timingNote) console.log(timingNote);
  for (const warning of slowdowns) console.log(`SLOWER ${warning}`);
  for (const note of skipped) console.log(`skipped ${note}`);
  for (const note of partialNotes) console.log(note);
  if (!compareMetrics) console.log('Scan coverage differs from the baseline. Label checks apply where available.');
  for (const { rule, before, after } of deltas) console.log(`count delta ${rule}: ${before} -> ${after}`);
  for (const regression of regressions) console.log(`REGRESSION ${regression}`);
  if (unscoredRules.length) console.log(`No scanned corpus labels for ${unscoredRules.join(', ')}.`);
  if (belowFloor.length > 0) console.log(`Below precision floor (${PRECISION_FLOOR}):`);
  for (const key of belowFloor) console.log(`  ${key} precision ${current.rules[key].precision}`);
  if (belowMinPrecision.length > 0) console.log(`Below --min-precision (${minPrecision}):`);
  for (const key of belowMinPrecision) {
    const value = key === 'overall' ? overallPrecision(current.rules) : current.rules[key].precision;
    console.log(`  ${key} precision ${value}`);
  }
  return exitCode;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename)
  main(process.argv.slice(2))
    .then((code) => {
      process.exitCode = code;
    })
    .catch((error: unknown) => {
      const text = error instanceof Error ? error.message : String(error);
      console.error(text.replaceAll(/[\r\n]+/g, ' '));
      process.exitCode = 1;
    });

export {
  normalizeFile,
  scoreUnits,
  findRegressions,
  countDeltas,
  labelStates,
  labelKey,
  findStaleLabelKeys,
  findBelowFloor,
  parseArgs,
  parseMinPrecision,
  parseScan,
  parseCombinedScan,
  partitionRepos,
  HEAVY_REPOS,
  overallPrecision,
  findBelowMinPrecision,
  formatTimings,
  main,
  PRECISION_FLOOR,
  MINIMUM_LABELS_FOR_FLOOR,
};
