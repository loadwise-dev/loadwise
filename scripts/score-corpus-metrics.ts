// Scores observed findings against reviewed labels and checks score regressions.
import path from 'node:path';
import { normalizeSlashes } from '../lib/shared/system/posix-path.js';
import { crossFileRules, partiallyCheckedRules } from '../lib/shared/rules/maintainability/rule-ids.js';
import { STANDALONE_RELIABILITY_RULE } from './score-corpus-runner.js';
import type { ScoredFinding } from './score-corpus-runner.js';
import type { TimingBaseline } from './score-corpus-timings.js';
import type { Provenance } from './score-corpus-evidence.js';
import { isDefaultHidingReason } from '../lib/shared/review-first-rules.js';
import { codeAtLine, createLineReader } from './score-corpus-label-code.js';
import { occurrenceKeys } from './score-corpus-identity.js';

const PRECISION_FLOOR = 0.8;
const MINIMUM_LABELS_FOR_FLOOR = 10;
const CORPUS_PATH_MARKER = 'loadwise-corpus/';
const unscorablePartialMaintRules = new Set([...crossFileRules, ...partiallyCheckedRules]);

/** One hand-labelled finding in bench/corpus/labels. */
interface Label {
  pillar: string;
  ruleId: string;
  file: string;
  line: number;
  verdict: string;
  note: string;
  /** Hash of the labelled line's text; lets the label follow its line when the line number shifts. */
  code?: string;
  /** false on a tp or missed label: the finding is true but not worth acting on. Scored as a TP. */
  useful?: boolean;
}

/** One scanned repo and pillar. */
interface ScanUnit {
  repo: string;
  pillar: string;
  findings: ScoredFinding[];
  resolveFile?: (file: string) => string | undefined;
  unparsedFiles?: ReadonlySet<string>;
  standaloneOnly?: boolean;
  /** Checkout of the repo, used to hash finding lines for the label `code` fallback. */
  sourceDir?: string;
  /** The pinned commit to read those lines from, so local edits in the checkout cannot change a score. */
  sourceCommit?: string;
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
  /** True when the label matched a finding by line content because its line number had moved. */
  viaHash?: boolean;
  /** The line of the finding a hash match claimed. */
  findingLine?: number;
  /** True when competing labels of opposite verdicts made the match undecidable; counted as neither hit nor miss. */
  ambiguous?: boolean;
}

interface ScoreResult {
  rules: StatsByRule;
  labelResults: LabelResult[];
}

/** bench/corpus/scores.json. */
interface StoredScores {
  provenance?: Provenance;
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

function isRepositoryFile(file: string, windowsPath: boolean): boolean {
  return Boolean(
    file.trim() &&
    !file.includes('\0') &&
    (!windowsPath || !/^[a-z]:/i.test(file)) &&
    file.split('/').every((part) => part && part !== '.' && part !== '..'),
  );
}

interface UnitPathContext {
  repo: string;
  pillar: string;
  workingDir: string;
  repoDir: string;
  legacyReplay: boolean;
}

function resolveUnitFile(file: string, { repo, pillar, workingDir, repoDir, legacyReplay }: UnitPathContext) {
  // Older saved reports lack producer roots. Only an absolute drive path from the
  // working-directory-relative reliability reporter provides Windows provenance.
  if (legacyReplay && file.includes('\\')) {
    if (pillar !== 'rel' || !/^[a-z]:[\\/]/i.test(file)) return;
    const legacy = normalizeFile(file, repo);
    return isRepositoryFile(legacy, true) ? legacy : undefined;
  }
  const windowsPath = !path.posix.isAbsolute(workingDir);
  const flavor = windowsPath ? path.win32 : path.posix;
  const input = windowsPath ? normalizeSlashes(file) : file;
  // Maintainability emits repo-relative paths. Reliability uses the child process working directory.
  if (pillar === 'maint' && isRepositoryFile(input, windowsPath)) return input;
  const resolved = flavor.relative(repoDir, flavor.resolve(workingDir, input));
  const relative = windowsPath ? normalizeSlashes(resolved) : resolved;
  if (isRepositoryFile(relative, windowsPath)) return relative;
  if (legacyReplay) {
    // Historical reports were portable when their paths contained the default corpus folder.
    const legacy = normalizeFile(input, repo);
    if (isRepositoryFile(legacy, true)) return legacy;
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

/** A scored default-level finding; `claimed` is set once a label accounts for it. */
interface ScoredSite {
  ruleId: string;
  file: string;
  line: number;
  stats: RuleStats;
  claimed: boolean;
  ambiguous?: boolean;
}

interface LabelMatch {
  /** The line of the claimed finding, set when it differs from the label's line. */
  findingLine?: number;
  ambiguous?: true;
}

const isFpVerdict = (label: Label) => label.verdict === 'fp';

// Resolve all disputes at this distance together. Removing one can otherwise hide the shortage
// for another. Only pairs connected by a shared label or finding can compete with each other.
function disputedPairs(nearest: readonly { label: Label; site: ScoredSite }[]) {
  const byLabel = groupBy(nearest, ({ label }) => label);
  const bySite = groupBy(nearest, ({ site }) => site);
  const disputedLabels = new Set<Label>();
  const disputedSites = new Set<ScoredSite>();
  const visited = new Set<Label>();
  for (const start of byLabel.keys()) {
    if (visited.has(start)) continue;
    const labels = new Set([start]);
    const sites = new Set<ScoredSite>();
    for (const label of labels) {
      visited.add(label);
      for (const { site } of byLabel.get(label) ?? []) {
        if (sites.has(site)) continue;
        sites.add(site);
        for (const pair of bySite.get(site) ?? []) labels.add(pair.label);
      }
    }
    if (![...labels].some((label) => isFpVerdict(label) !== isFpVerdict(start))) continue;
    for (const label of labels) disputedLabels.add(label);
    for (const site of sites) disputedSites.add(site);
  }
  return { disputedLabels, disputedSites };
}

// Pairs the competing labels and findings of one group one-to-one, nearest first. Ties break on the finding line
// and then the label's file order, which only decides between labels of the same verdict class. When findings run
// short and competing nearest pairs include both an FP label and a TP or missed label, the choice would decide
// the score, so those labels are left unresolved and their findings stay unlabelled for review.
function matchGroup(labels: readonly Label[], sites: readonly ScoredSite[], matches: Map<Label, LabelMatch>): void {
  let openLabels = labels.map((label, order) => ({ label, order }));
  let openSites = sites.filter((site) => !site.claimed);
  while (openLabels.length && openSites.length) {
    const pairs = openLabels
      .flatMap((entry) =>
        openSites.map((site) => ({ ...entry, site, distance: Math.abs(site.line - entry.label.line) })),
      )
      .sort(
        (first, second) =>
          first.distance - second.distance || first.site.line - second.site.line || first.order - second.order,
      );
    if (openSites.length < openLabels.length && pairs[1]?.distance === pairs[0].distance) {
      const nearest = pairs.filter(({ distance }) => distance === pairs[0].distance);
      const { disputedLabels, disputedSites } = disputedPairs(nearest);
      if (disputedLabels.size) {
        for (const label of disputedLabels) matches.set(label, { ambiguous: true });
        openLabels = openLabels.filter(({ label }) => !disputedLabels.has(label));
        openSites = openSites.filter((site) => !disputedSites.has(site));
        continue;
      }
    }
    const [{ label, site }] = pairs;
    site.claimed = true;
    matches.set(label, site.line === label.line ? {} : { findingLine: site.line });
    openLabels = openLabels.filter((entry) => entry.label !== label);
    openSites = openSites.filter((entry) => entry !== site);
  }
}

function groupBy<Item, Key>(items: readonly Item[], keyOf: (item: Item) => Key | undefined): Map<Key, Item[]> {
  const groups = new Map<Key, Item[]>();
  for (const item of items) {
    const key = keyOf(item);
    if (key === undefined) continue;
    const group = groups.get(key) ?? [];
    group.push(item);
    groups.set(key, group);
  }
  return groups;
}

// Exact lines first: each finding satisfies at most one label, so two labels on one line need two findings there.
// A label left without a finding may then match the same rule in the same file at a line whose text hashes to the
// label's `code`, read from the pinned commit when one is given.
function matchLabels(labels: readonly Label[], sites: readonly ScoredSite[], unit: ScanUnit): Map<Label, LabelMatch> {
  const matches = new Map<Label, LabelMatch>();
  const sitesAt = groupBy(sites, locationKey);
  for (const [key, group] of groupBy(labels, locationKey)) {
    const exact = sitesAt.get(key);
    if (!exact) continue;
    // Every distance is zero here. Reserve disputed findings for review so a moved label cannot claim them.
    if (exact.length < group.length && group.some((label) => isFpVerdict(label) !== isFpVerdict(group[0]))) {
      for (const label of group) matches.set(label, { ambiguous: true });
      for (const site of exact) site.ambiguous = true;
      continue;
    }
    for (let index = 0; index < Math.min(group.length, exact.length); index++) {
      matches.set(group[index], {});
      exact[index].claimed = true;
    }
  }
  if (!unit.sourceDir || !sites.length || matches.size === labels.length) return matches;
  const target = ({ ruleId, file }: Pick<Label, 'ruleId' | 'file'>) => `${ruleId}\0${file}`;
  const pending = groupBy(labels, (label) => (label.code && !matches.has(label) ? target(label) : undefined));
  if (!pending.size) return matches;
  // Reading a pinned source can launch Git. Only open files that could still supply a matching finding.
  const available = groupBy(sites, (site) => {
    if (site.claimed || site.ambiguous) return undefined;
    const key = target(site);
    return pending.has(key) ? key : undefined;
  });
  const readLines = createLineReader(unit.sourceDir, unit.sourceCommit);
  for (const [key, candidates] of pending) {
    const open = available.get(key);
    if (!open) continue;
    const lines = readLines(candidates[0].file);
    // If the original line is unchanged, identical text elsewhere belongs to another site.
    const moved = groupBy(candidates, (label) =>
      codeAtLine(lines, label.line) === label.code ? undefined : label.code,
    );
    if (!moved.size) continue;
    const sitesByHash = groupBy(open, (site) => codeAtLine(lines, site.line));
    for (const [hash, group] of moved) matchGroup(group, sitesByHash.get(hash) ?? [], matches);
  }
  return matches;
}

interface ScoreOptions {
  /** Score findings hidden only by the default visibility policy as if they were shown. */
  includePolicyHidden?: boolean;
}

/** The unique identity of each label of a repo; see score-corpus-identity.ts. */
function labelIdentities(repo: string, labels: readonly Label[]): Map<Label, string> {
  const keys = occurrenceKeys(labels, (label) => labelKey(repo, label));
  return new Map(labels.map((label, index) => [label, keys[index]]));
}

function countLabel(stats: RuleStats, label: Label, present: boolean): void {
  if (label.verdict === 'fp') {
    if (present) stats.fp++;
  } else if (present) {
    stats.tp++;
  } else {
    stats.missed++;
  }
}

// A unit is one scanned repo and pillar: { repo, pillar, findings: [{ ruleId, file, line,
// contextualReason }] }. A "missed" label that is now reported counts as a TP; a "tp" label that
// vanished counts against recall. A label left ambiguous counts in neither.
function scoreUnits(
  units: readonly ScanUnit[],
  labelsByRepo: Record<string, Label[]>,
  { includePolicyHidden = false }: ScoreOptions = {},
): ScoreResult {
  const rules: StatsByRule = {};
  const labelResults: LabelResult[] = [];
  const statsFor = (pillar: string, ruleId: string) => (rules[ruleKey(pillar, ruleId)] ??= emptyRuleStats());
  const identitiesByRepo = new Map<string, Map<Label, string>>();

  for (const unit of units) {
    const ruleCovered = (ruleId: string) =>
      coversRule(unit.pillar, ruleId, Boolean(unit.unparsedFiles), unit.standaloneOnly);
    const repoLabels = labelsByRepo[unit.repo] ?? [];
    let identities = identitiesByRepo.get(unit.repo);
    if (!identities) identitiesByRepo.set(unit.repo, (identities = labelIdentities(unit.repo, repoLabels)));
    const labels = repoLabels.filter(
      (label) => label.pillar === unit.pillar && !unit.unparsedFiles?.has(label.file) && ruleCovered(label.ruleId),
    );
    const scoredFindings: ScoredSite[] = [];

    for (const finding of unit.findings) {
      if (!ruleCovered(finding.ruleId)) continue;
      const resolved = unit.resolveFile?.(finding.file);
      if (resolved && unit.unparsedFiles?.has(resolved)) continue;
      const stats = statsFor(unit.pillar, finding.ruleId);
      const shown =
        !finding.contextualReason || (includePolicyHidden && isDefaultHidingReason(finding.contextualReason));
      if (!shown) {
        stats.contextual++;
        continue;
      }
      stats.findings++;
      const file = resolved ?? (unit.resolveFile ? finding.file : normalizeFile(finding.file, unit.repo));
      scoredFindings.push({ ruleId: finding.ruleId, file, line: finding.line, stats, claimed: false });
    }

    const matches = matchLabels(labels, scoredFindings, unit);
    for (const site of scoredFindings) if (!site.claimed) site.stats.unlabelled++;

    for (const label of labels) {
      const match = matches.get(label);
      const ambiguous = Boolean(match?.ambiguous);
      const present = Boolean(match) && !ambiguous;
      if (!ambiguous) countLabel(statsFor(unit.pillar, label.ruleId), label, present);
      labelResults.push({
        key: identities.get(label) ?? labelKey(unit.repo, label),
        repo: unit.repo,
        label,
        present,
        ...(match?.findingLine !== undefined && { viaHash: true, findingLine: match.findingLine }),
        ...(ambiguous && { ambiguous }),
      });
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

// Stored scores are rounded to four places, which can hide a decline or move a result across a threshold.
function exactRatio(positives: number, errors: number): number | null {
  const total = positives + errors;
  return total === 0 ? null : positives / total;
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
    if (result.ambiguous) continue;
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
      const errors = metric === 'precision' ? 'fp' : 'missed';
      const beforeValue = exactRatio(before.tp, before[errors]);
      if (beforeValue === null) continue;
      const afterValue = exactRatio(after.tp, after[errors]) ?? 0;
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

// Only default-level findings are scored into tp/fp (contextual ones are counted separately), so
// the floor judges exactly the findings users see by default.
function findBelowFloor(rules: StatsByRule, exceptions: readonly { rule: string }[]): string[] {
  const excepted = new Set(exceptions.map((exception) => exception.rule));
  return Object.keys(rules)
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
    .filter((key) => {
      const { tp, fp } = rules[key];
      return tp + fp >= MINIMUM_LABELS_FOR_FLOOR && tp / (tp + fp) < PRECISION_FLOOR && !excepted.has(key);
    });
}

export function checkerTotals(rules: StatsByRule, pillars: readonly string[]): StatsByRule {
  const totals = Object.fromEntries(pillars.map((pillar) => [pillar, emptyRuleStats()]));
  for (const [key, rule] of Object.entries(rules)) {
    const total = totals[key.split('/')[0]];
    if (!total) continue;
    for (const field of ['tp', 'fp', 'missed', 'unlabelled', 'findings', 'contextual'] as const)
      total[field] += rule[field];
  }
  for (const total of Object.values(totals)) {
    total.precision = ratio(total.tp, total.tp + total.fp);
    total.recall = ratio(total.tp, total.tp + total.missed);
  }
  return totals;
}

export function checkerFailures(totals: StatsByRule): string[] {
  return Object.entries(totals).flatMap(([name, { tp, fp }]) => {
    if (tp + fp === 0) return [name + ': no labelled TP or FP samples'];
    return tp / (tp + fp) < 0.9 ? [name + ': labelled precision below 90%'] : [];
  });
}

/** Compare only sites covered before the change. Recovered files are scored separately in the full totals. */
export function onBaselineCoverage(units: readonly ScanUnit[], baseline: StoredScores): ScanUnit[] {
  return units.map((unit) => {
    const key = `${unit.repo}.${unit.pillar}`;
    const files = baseline.partial?.[key];
    const standaloneOnly = baseline.partialStandalone?.includes(key);
    if (!files && !standaloneOnly) return unit;
    return {
      ...unit,
      unparsedFiles: files ? new Set([...files, ...(unit.unparsedFiles ?? [])]) : unit.unparsedFiles,
      standaloneOnly: unit.standaloneOnly || standaloneOnly,
    };
  });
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

function overallCounts(rules: StatsByRule) {
  let tp = 0;
  let fp = 0;
  for (const stats of Object.values(rules)) {
    tp += stats.tp;
    fp += stats.fp;
  }
  return { tp, fp };
}

function overallPrecision(rules: StatsByRule): number | null {
  const { tp, fp } = overallCounts(rules);
  return ratio(tp, tp + fp);
}

export function precisionForGate(rules: StatsByRule, key: string): number | null {
  const { tp, fp } = key === 'overall' ? overallCounts(rules) : rules[key];
  return exactRatio(tp, fp);
}

function findBelowMinPrecision(rules: StatsByRule, minPrecision: number): string[] {
  return Object.keys(rules)
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
    .concat('overall')
    .filter((key) => {
      const precision = precisionForGate(rules, key);
      return precision !== null && precision < minPrecision;
    });
}

function precisionGate(rules: StatsByRule, minimum: number | undefined) {
  const belowMinPrecision = minimum === undefined ? [] : findBelowMinPrecision(rules, minimum);
  const insufficientPrecisionEvidence = minimum !== undefined && overallPrecision(rules) === null;
  if (insufficientPrecisionEvidence)
    console.error('Insufficient evidence for --min-precision: no labelled TP or FP samples.');
  return { belowMinPrecision, insufficientPrecisionEvidence };
}

export {
  PRECISION_FLOOR,
  MINIMUM_LABELS_FOR_FLOOR,
  normalizeFile,
  resolveUnitFile,
  coversRule,
  ruleKey,
  labelKey,
  scoreUnits,
  findRegressions,
  labelStates,
  countDeltas,
  findBelowFloor,
  parseMinPrecision,
  overallPrecision,
  findBelowMinPrecision,
  precisionGate,
  labelIdentities,
};
export type { Label, LabelResult, ScanUnit, ScoreResult, StatsByRule, StoredScores };
