// Release gate for rule visibility: lists default-output precision per rule from saved scorer reports and flags
// rules whose default visibility disagrees with the evidence.
// Usage: node dist/scripts/rule-gate.js --from <dev-reports> [--holdout-from <holdout-reports>]
//        [--holdout-purpose <text>] [--json]
// A hidden rule is suggested for default output by the same criterion and code that admit rules in
// scripts/rule-admission.ts (isAdmitted with the criteria in bench/corpus/admission-pool.json: enough labelled
// sites from enough repos, precision and the plain Wilson 95% lower bound over the pooled sites). A shown rule is
// suggested for hiding only when that Wilson upper bound is below HIDE_BELOW_PRECISION, with the same minimum
// sites and repos. A rule whose point estimate crosses a threshold but whose evidence does not, or that has too few
// labelled sites or repos, is reported as insufficient-evidence and left unchanged. The repo-clustered interval is
// reported as an extra column only. --holdout-from requires --holdout-purpose: each run is logged against the
// holdout budget.
// Every report directory must replay to a complete scan (no skipped checker run) with labelled sites; otherwise the
// gate prints why and exits 2 without deciding. Evidence covers findings hidden only by the visibility policy
// (the scorer's candidate measurement), so a hidden rule can earn default output; analyzer-contextual findings
// stay out.
// Exit 1 when any rule should be hidden or shown, 0 otherwise.
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { isRuleHiddenByDefault } from '../lib/shared/review-first-rules.js';
import { packagePath, packageRoot } from '../lib/shared/package-root.js';
import { isRecord } from '../lib/shared/system/is-record.js';
import { terminalSafe } from '../lib/shared/system/terminal-safe.js';
import { isAdmitted, readPool } from './rule-admission.js';
import type { AdmissionCriteria } from './rule-admission.js';
import { readBaseline, SCORES_PATH } from './score-corpus-inputs.js';
import { clusteredInterval, wilsonInterval } from './score-corpus-intervals.js';
import type { ClusterCounts, Interval, RuleClusters } from './score-corpus-intervals.js';

// The admission pool's threshold, the one decideRules applies, so other tools cannot drift from it.
export const MIN_LABELLED_SITES = readPool(packageRoot).criteria.minLabelledSites;
export const HIDE_BELOW_PRECISION = 0.2;
const SCORER_TIMEOUT_MS = 10 * 60 * 1000;
const SCORER_MAX_BUFFER_BYTES = 256 * 1024 * 1024;
/** Missing or incomplete evidence: distinct from 1, which reports a needed visibility change. */
export const EVIDENCE_FAILURE_EXIT = 2;
// The scorer reports skipped units and the holdout over-budget warning on stderr; the gate must not hide them.
export const SCORER_STDIO = ['ignore', 'pipe', 'inherit'] as const;

export interface RuleCounts {
  tp: number;
  fp: number;
}

/** Per repo (prefixed with its corpus, e.g. `dev:Ghost`), the labelled TPs and FPs of one rule. */
export type RepoCounts = Record<string, RuleCounts>;

export type RuleAction = 'hide' | 'show' | 'keep' | 'insufficient-evidence';

export interface RuleDecision {
  rule: string;
  tp: number;
  fp: number;
  n: number;
  repos: number;
  precision: number | null;
  /** Plain Wilson 95% interval over the pooled sites, as rule admission computes it; null without labelled sites. */
  wilson: { lower: number; upper: number } | null;
  /** Repo-clustered 95% interval of precision, reported for reference only; null without labelled sites. */
  interval: Interval | null;
  hiddenByDefault: boolean;
  action: RuleAction;
}

// Rule keys are "<pillar>/<ruleId>"; the hidden set holds bare rule ids.
export function decideRules(
  countsByRepo: Readonly<Record<string, RepoCounts>>,
  hiddenRuleIds: ReadonlySet<string>,
  criteria: AdmissionCriteria = readPool(packageRoot).criteria,
): RuleDecision[] {
  return Object.entries(countsByRepo)
    .map(([rule, repos]): RuleDecision => {
      const clusters = Object.values(repos).map(({ tp, fp }) => ({ successes: tp, trials: tp + fp }));
      const tp = clusters.reduce((sum, { successes }) => sum + successes, 0);
      const n = clusters.reduce((sum, { trials }) => sum + trials, 0);
      const repoCount = clusters.filter(({ trials }) => trials > 0).length;
      const precision = n === 0 ? null : tp / n;
      const wilson = n === 0 ? null : wilsonInterval(tp, n);
      const interval = clusteredInterval(clusters);
      const hiddenByDefault = hiddenRuleIds.has(rule.slice(rule.indexOf('/') + 1));
      const decision = { rule, tp, fp: n - tp, n, repos: repoCount, precision, wilson, interval, hiddenByDefault };
      return { ...decision, action: actionFor(decision, criteria) };
    })
    .sort((a, b) => a.rule.localeCompare(b.rule));
}

export function actionFor(
  decision: Pick<RuleDecision, 'rule' | 'tp' | 'n' | 'repos' | 'precision' | 'wilson' | 'hiddenByDefault'>,
  criteria: AdmissionCriteria,
): RuleAction {
  const { rule, tp, n, repos, precision, wilson, hiddenByDefault } = decision;
  if (precision === null || !wilson) return 'keep';
  if (n < criteria.minLabelledSites || repos < criteria.minRepos) return 'insufficient-evidence';
  if (hiddenByDefault) {
    const evidence = {
      rule,
      pillar: rule.slice(0, rule.indexOf('/')),
      tp,
      n,
      repos,
      precision,
      lowerBound: wilson.lower,
    };
    if (isAdmitted(evidence, criteria)) return 'show';
    return precision >= criteria.minPrecision ? 'insufficient-evidence' : 'keep';
  }
  if (wilson.upper < HIDE_BELOW_PRECISION) return 'hide';
  return precision < HIDE_BELOW_PRECISION ? 'insufficient-evidence' : 'keep';
}

/** The sources, such as a holdout, that contribute no labelled TP or FP site: their consultation decides nothing. */
export function sourcesWithoutSites(
  sources: readonly { prefix: string; clusters: Readonly<Record<string, RepoCounts>> }[],
): string[] {
  return sources
    .filter(({ clusters }) =>
      Object.values(clusters).every((repos) => Object.values(repos).every(({ tp, fp }) => tp + fp === 0)),
    )
    .map(({ prefix }) => prefix);
}

/** Keeps every repo a separate cluster; the prefix keeps a dev and a holdout repo of the same name apart. */
export function mergeCounts(
  ...sources: readonly { prefix: string; clusters: Readonly<Record<string, RepoCounts>> }[]
): Record<string, RepoCounts> {
  const merged: Record<string, RepoCounts> = {};
  for (const { prefix, clusters } of sources)
    for (const [rule, repos] of Object.entries(clusters)) {
      const entry = (merged[rule] ??= {});
      for (const [repo, { tp, fp }] of Object.entries(repos)) {
        const counts = (entry[`${prefix}:${repo}`] ??= { tp: 0, fp: 0 });
        counts.tp += tp;
        counts.fp += fp;
      }
    }
  return merged;
}

export interface ScorerReport {
  rules: Record<string, RuleCounts>;
  ruleClusters?: Record<string, Record<string, ClusterCounts>>;
  /** Per-repo counts with findings hidden only by the visibility policy scored as shown. */
  candidateRuleClusters?: Record<string, Record<string, ClusterCounts>>;
  scanned?: string[];
  skipped?: string[];
  partial?: Record<string, string[]>;
  partialStandalone?: string[];
  /** Set by the scorer for a --labelled-scope run, which is a diagnostic shortcut and never evidence. */
  scoped?: boolean;
}

/** Parser omissions a reviewer already accepted, normally the stored baseline's coverage. */
export interface ReviewedCoverage {
  partial?: Record<string, string[]>;
  partialStandalone?: string[];
}

/** What a scorer replay covered, kept in the gate's output so a reviewer can see what the evidence spans. */
export interface Coverage {
  scanned: string[];
  skipped: string[];
  partial: Record<string, string[]>;
  partialStandalone: string[];
}

// Hidden rules have no default-level findings, so their evidence is the candidate measurement. Older reports lack
// per-repo counts; each of their rules then counts as one cluster.
export function repoCountsFromReport(report: ScorerReport): Record<string, RepoCounts> {
  const clusters = report.candidateRuleClusters ?? report.ruleClusters;
  if (clusters) return mapClusters(clusters);
  return Object.fromEntries(Object.entries(report.rules).map(([rule, { tp, fp }]) => [rule, { all: { tp, fp } }]));
}

function mapClusters(clusters: RuleClusters): Record<string, RepoCounts> {
  return Object.fromEntries(
    Object.entries(clusters).map(([rule, repos]) => [
      rule,
      Object.fromEntries(Object.entries(repos).map(([repo, { tp, fp }]) => [repo, { tp, fp }])),
    ]),
  );
}

const isStringArray = (value: unknown): value is string[] =>
  Array.isArray(value) && value.every((entry) => typeof entry === 'string');

/** Thrown when a report directory cannot serve as evidence; the gate then exits 2 rather than deciding. */
export class EvidenceError extends Error {}

/**
 * Parses a scorer report and checks that it is complete evidence. Partial units (files a parser skipped) were
 * reviewed when the baseline accepted them and stay visible in the coverage; a skipped unit or an empty scan means
 * missing evidence.
 */
export function readScorerReport(
  stdout: string,
  reportsDir: string,
  reviewed?: ReviewedCoverage,
): { report: ScorerReport; coverage: Coverage } {
  let report: ScorerReport;
  try {
    report = JSON.parse(stdout);
  } catch {
    throw new EvidenceError(`The scorer failed on ${reportsDir} without printing a report.`);
  }
  if (!isRecord(report) || !isRecord(report.rules))
    throw new EvidenceError(`The scorer output for ${reportsDir} is not a score report.`);
  if (report.scoped)
    throw new EvidenceError(`${reportsDir} holds a --labelled-scope run, which covers only part of each repository.`);
  const { scanned = [], skipped = [], partial = {}, partialStandalone = [] } = report;
  if (
    !isStringArray(scanned) ||
    !isStringArray(skipped) ||
    !isStringArray(partialStandalone) ||
    !isRecord(partial) ||
    !Object.values(partial).every(isStringArray)
  )
    throw new EvidenceError(`The scorer output for ${reportsDir} has malformed coverage fields.`);
  const coverage: Coverage = { scanned, skipped, partial, partialStandalone };
  if (!coverage.scanned.length) throw new EvidenceError(`${reportsDir} holds no scorable reports.`);
  if (coverage.skipped.length)
    throw new EvidenceError(`${reportsDir} is incomplete:\n${coverage.skipped.map((note) => `  ${note}`).join('\n')}`);
  if (reviewed) {
    const unreviewed = [
      ...Object.entries(coverage.partial).flatMap(([unit, files]) =>
        files.some((file) => !reviewed.partial?.[unit]?.includes(file)) ? [`${unit}: parser-skipped files`] : [],
      ),
      ...coverage.partialStandalone
        .filter((unit) => !reviewed.partialStandalone?.includes(unit))
        .map((unit) => `${unit}: standalone-only coverage`),
    ];
    if (unreviewed.length)
      throw new EvidenceError(
        `${reportsDir} omits files no reviewer accepted:\n${unreviewed.map((note) => `  ${note}`).join('\n')}`,
      );
  }
  return { report, coverage };
}

// The scorer already resolves saved reports against labels, so replay it rather than duplicating that matching.
export function scorerArguments(reportsDir: string, holdoutPurpose?: string): string[] {
  const reports = path.resolve(reportsDir);
  if (!fs.statSync(reports, { throwIfNoEntry: false })?.isDirectory())
    throw new EvidenceError(`${reportsDir} is not a reports directory.`);
  // Single `--flag=value` arguments: no value can be read as another scorer flag.
  const args = [packagePath('dist', 'scripts', 'score-corpus.js'), `--from=${reports}`, '--json'];
  if (!holdoutPurpose) return args;
  if (holdoutPurpose.startsWith('-')) throw new Error('--holdout-purpose must be plain text, not a flag.');
  args.push('--holdout', `--holdout-purpose=${holdoutPurpose}`);
  return args;
}

function replayScorer(reportsDir: string, holdoutPurpose?: string) {
  const args = scorerArguments(reportsDir, holdoutPurpose);
  let stdout: string;
  try {
    stdout = execFileSync(process.execPath, args, {
      encoding: 'utf8',
      timeout: SCORER_TIMEOUT_MS,
      maxBuffer: SCORER_MAX_BUFFER_BYTES,
      stdio: [...SCORER_STDIO],
    });
  } catch (error) {
    // The scorer exits 1 for regressions but still prints its report; any other failure is not a completed replay.
    if (!isRecord(error) || typeof error.stdout !== 'string') throw error;
    if (error.status !== 1)
      throw new EvidenceError(`The scorer replay of ${reportsDir} did not complete (exit ${String(error.status)}).`, {
        cause: error,
      });
    stdout = error.stdout;
  }
  const { report, coverage } = readScorerReport(stdout, reportsDir, readBaseline(SCORES_PATH));
  return { clusters: repoCountsFromReport(report), coverage };
}

interface GateArguments {
  from?: string;
  'holdout-from'?: string;
  'holdout-purpose'?: string;
  json: boolean;
}

// Strict, like score-corpus: a misspelled flag such as --jsonn is rejected instead of silently ignored.
function parseGateArguments(argv: readonly string[]): GateArguments {
  const options: GateArguments = { json: false };
  for (let index = 0; index < argv.length; index++) {
    const raw = argv[index];
    const [name, inline] = raw.startsWith('--') ? raw.slice(2).split(/=(.*)/s, 2) : [undefined, undefined];
    if (name === 'json' && inline === undefined) {
      options.json = true;
      continue;
    }
    if (name !== 'from' && name !== 'holdout-from' && name !== 'holdout-purpose')
      throw new Error(`Unknown argument: ${raw}`);
    const value = inline ?? argv[++index];
    if (value === undefined) throw new Error(`Missing value for --${name}`);
    options[name] = value;
  }
  return options;
}

const percent = (value: number | null) => (value === null ? '-' : `${Math.round(value * 100)}%`);
const bounds = (interval: { lower: number; upper: number } | null) =>
  interval ? `[${percent(interval.lower)}, ${percent(interval.upper)}]` : '-';
const ACTION_LABELS: Record<RuleAction, string> = {
  hide: 'HIDE',
  show: 'SHOW',
  keep: '',
  'insufficient-evidence': 'insufficient evidence',
};

export function main(argv: readonly string[]): number {
  const options = parseGateArguments(argv);
  const devDir = options.from;
  if (!devDir) throw new Error('Pass --from <dev-reports> (and optionally --holdout-from <holdout-reports>).');
  const holdoutDir = options['holdout-from'];
  // An empty value, such as an unset shell variable, must not silently drop the holdout.
  if (holdoutDir !== undefined && !holdoutDir.trim()) throw new Error('--holdout-from needs a reports directory.');
  const holdoutPurpose = options['holdout-purpose']?.trim();
  if (holdoutDir && !holdoutPurpose)
    throw new Error('--holdout-from requires --holdout-purpose <text>: every holdout consultation is logged.');
  let sources: { prefix: string; clusters: Record<string, RepoCounts>; coverage: Coverage }[];
  try {
    sources = [
      { prefix: 'dev', ...replayScorer(devDir) },
      ...(holdoutDir ? [{ prefix: 'holdout', ...replayScorer(holdoutDir, holdoutPurpose) }] : []),
    ];
  } catch (error) {
    if (!(error instanceof EvidenceError)) throw error;
    console.error(terminalSafe(`No decision: ${error.message}`));
    return EVIDENCE_FAILURE_EXIT;
  }
  const empty = sourcesWithoutSites(sources);
  if (empty.length) {
    console.error(`No decision: the ${empty.join(' and ')} reports hold no labelled TP or FP sites.`);
    return EVIDENCE_FAILURE_EXIT;
  }
  const counts = mergeCounts(...sources);
  const hiddenRuleIds = new Set(
    Object.keys(counts)
      .map((rule) => rule.slice(rule.indexOf('/') + 1))
      .filter(isRuleHiddenByDefault),
  );
  const decisions = decideRules(counts, hiddenRuleIds);
  if (!decisions.some(({ n }) => n > 0)) {
    console.error('No decision: the reports hold no labelled TP or FP sites.');
    return EVIDENCE_FAILURE_EXIT;
  }
  const coverage = Object.fromEntries(sources.map(({ prefix, coverage: sourceCoverage }) => [prefix, sourceCoverage]));
  const changes = decisions.filter(({ action }) => action === 'hide' || action === 'show');
  const insufficient = decisions.filter(({ action }) => action === 'insufficient-evidence');
  if (options.json) console.log(JSON.stringify({ coverage, decisions, changes, insufficient }, null, 2));
  else {
    for (const { rule, tp, fp, n, precision, wilson, interval, hiddenByDefault, action } of decisions.filter(
      ({ n: sites }) => sites > 0,
    ))
      console.log(
        `${rule.padEnd(52)} n=${String(n).padStart(3)} tp=${String(tp).padStart(3)} fp=${String(fp).padStart(3)} ` +
          `prec=${percent(precision).padStart(4)} wilson95=${bounds(wilson).padEnd(10)} ` +
          `clustered95=${bounds(interval).padEnd(10)} ` +
          `${hiddenByDefault ? 'hidden' : 'shown '} ${ACTION_LABELS[action]}`,
      );
    console.log(`${changes.length} rule(s) need a visibility change.`);
    console.log(`${insufficient.length} rule(s) have insufficient evidence for a decision.`);
    for (const [prefix, { scanned, partial }] of Object.entries(coverage))
      console.log(
        `${prefix}: ${scanned.length} checker runs, ${Object.keys(partial).length} with parser-skipped files.`,
      );
  }
  return changes.length ? 1 : 0;
}

// Exits 0 and 1 are decisions; a usage error or any other failure must not read as one.
function runFromCommandLine(): number {
  try {
    return main(process.argv.slice(2));
  } catch (error) {
    console.error(terminalSafe(`No decision: ${error instanceof Error ? error.message : String(error)}`));
    return EVIDENCE_FAILURE_EXIT;
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) process.exitCode = runFromCommandLine();
