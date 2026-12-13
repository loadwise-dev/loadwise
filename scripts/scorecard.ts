// Scorecard formatting and classification helpers for scripts/score-corpus.ts.
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { fileURLToPath, pathToFileURL } from 'node:url';
import * as perf from '../lib/performance/rule-ids.js';
import * as rel from '../lib/reliability/rule-ids.js';
import * as maint from '../lib/maintainability/rule-ids.js';
import * as sec from '../lib/security/rule-ids.js';
import * as a11y from '../lib/accessibility/rule-ids.js';
import { PRECISION_FLOOR } from './score-corpus-metrics.js';

const MEASURED_LABEL_COUNT = 10;
const STATUS_ORDER = ['not-scanned', 'unmeasured', 'thin', 'provisional', 'measured'] as const;
const LIB_DIR = path.join(import.meta.dirname, '..', 'lib');
const PRETTIER_BIN = path.join(
  path.dirname(fileURLToPath(import.meta.resolve('prettier/package.json'))),
  'bin',
  'prettier.cjs',
);
const PILLAR_LIB_DIRS: Record<string, readonly string[]> = {
  perf: [path.join(LIB_DIR, 'performance')],
  // Reliability builders live in both reliability/site-fixes and performance/site-fixes.
  rel: [path.join(LIB_DIR, 'reliability'), path.join(LIB_DIR, 'performance')],
  maint: [path.join(LIB_DIR, 'maintainability')],
  sec: [path.join(LIB_DIR, 'security')],
  a11y: [path.join(LIB_DIR, 'accessibility')],
};
const PILLARS: Record<string, string> = {
  perf: 'performance',
  rel: 'reliability',
  maint: 'maintainability',
  sec: 'security',
  a11y: 'accessibility',
};

type RuleStatus = (typeof STATUS_ORDER)[number];

interface LabelCounts {
  tp: number;
  fp: number;
  missed: number;
}

interface RegisteredPillar {
  ruleIds: string[];
  impactByRule: Record<string, string>;
}

interface ScorecardRow {
  pillar: string;
  ruleId: string;
  impact: string;
  tp: number;
  fp: number;
  missed: number;
  labels: number;
  precision: number | null;
  recall: number | null;
  hasFix: boolean;
  status: RuleStatus;
}

interface StoredScoreRule {
  tp?: number;
  fp?: number;
  missed?: number;
  precision?: number | null;
  recall?: number | null;
}

const ruleKey = (pillar: string, ruleId: string): string => `${pillar}/${ruleId}`;

function registeredRules(): Record<string, RegisteredPillar> {
  return {
    perf: { ruleIds: [...perf.knownRules], impactByRule: perf.impactByRule },
    rel: { ruleIds: [...rel.knownRules], impactByRule: rel.impactByRule },
    maint: { ruleIds: [...maint.knownRules], impactByRule: maint.impactByRule },
    sec: { ruleIds: sec.securityRules, impactByRule: sec.impactByRule },
    a11y: { ruleIds: [...a11y.knownRules], impactByRule: a11y.impactByRule },
  };
}

async function fixRuleIds(pillar: string): Promise<Set<string>> {
  // The usage inventory supplies verified review edits for this rule.
  const ruleIds = new Set<string>(pillar === 'maint' ? ['unused-export'] : []);
  let moduleCount = 0;
  for (const baseDir of PILLAR_LIB_DIRS[pillar] ?? []) {
    const directory = path.join(baseDir, 'site-fixes');
    if (!fs.existsSync(directory)) continue;
    for (const name of fs.readdirSync(directory).filter((file) => file.endsWith('.js'))) {
      moduleCount += 1;
      const loaded: { default?: Record<string, unknown> } = await import(
        pathToFileURL(path.join(directory, name)).href
      );
      const builders = loaded.default ?? loaded;
      for (const [ruleId, build] of Object.entries(builders)) {
        if (typeof build === 'function') ruleIds.add(ruleId);
      }
    }
  }
  if (moduleCount === 0) {
    throw new Error(`No compiled site-fixes modules found for ${pillar}; run the build first.`);
  }
  return ruleIds;
}

// A rule with enough labels stays provisional until its precision lower bound reaches the floor;
// with no scored TP or FP there is no precision evidence at all.
function classifyStatus(
  labelTotal: number,
  pillarScanned = true,
  { tp, fp }: { tp: number; fp: number } = { tp: 0, fp: 0 },
): RuleStatus {
  if (!pillarScanned) return 'not-scanned';
  if (labelTotal === 0) return 'unmeasured';
  if (labelTotal < MEASURED_LABEL_COUNT) return 'thin';
  const precisionBound = lowerConfidenceBound(tp, tp + fp);
  return precisionBound !== null && precisionBound >= PRECISION_FLOOR ? 'measured' : 'provisional';
}

function buildScorecard(
  registry: Record<string, RegisteredPillar>,
  labelCounts: Record<string, LabelCounts>,
  storedRules: Record<string, StoredScoreRule>,
  fixIdsByPillar: Record<string, ReadonlySet<string>>,
  scanned?: readonly string[],
): Record<string, ScorecardRow[]> {
  const scannedPillars = new Set(
    (scanned ?? Object.keys(registry).map((pillar) => `default.${pillar}`)).map(
      (entry) => entry.split('.').pop() ?? '',
    ),
  );
  const scorecard: Record<string, ScorecardRow[]> = {};
  for (const [pillar, { ruleIds, impactByRule }] of Object.entries(registry)) {
    const pillarScanned = scannedPillars.has(pillar);
    scorecard[pillar] = ruleIds.map((ruleId) => {
      const key = ruleKey(pillar, ruleId);
      const labelCount = labelCounts[key] ?? { tp: 0, fp: 0, missed: 0 };
      const labels = labelCount.tp + labelCount.fp + labelCount.missed;
      const stored = pillarScanned ? storedRules[key] : undefined;
      const { tp = 0, fp = 0 } = stored ?? {};
      return {
        pillar,
        ruleId,
        impact: impactByRule[ruleId] ?? '-',
        tp,
        fp,
        missed: stored?.missed ?? 0,
        labels,
        precision: stored?.precision ?? null,
        recall: stored?.recall ?? null,
        hasFix: fixIdsByPillar[pillar].has(ruleId),
        status: classifyStatus(labels, pillarScanned, { tp, fp }),
      };
    });
  }
  return scorecard;
}

function compareScorecardRows(left: ScorecardRow, right: ScorecardRow): number {
  const rank = (status: RuleStatus) => (status === 'not-scanned' ? 0 : status === 'unmeasured' ? 1 : 2);
  const statusGap = rank(left.status) - rank(right.status);
  if (statusGap !== 0) return statusGap;
  const leftPrecision = left.precision ?? Infinity;
  const rightPrecision = right.precision ?? Infinity;
  if (leftPrecision !== rightPrecision) return leftPrecision < rightPrecision ? -1 : 1;
  return left.ruleId.localeCompare(right.ruleId);
}

const percentText = (value: number | null): string => (value === null ? '-' : `${(value * 100).toFixed(0)}%`);

const CONFIDENCE_ALPHA = 0.05;
const CONFIDENCE_SEARCH_STEPS = 40;

// Invert the binomial upper tail for the one-sided Clopper–Pearson lower bound.
function lowerConfidenceBound(successes: number, total: number): number | null {
  if (total === 0) return null;
  if (successes === 0) return 0;
  if (successes === total) return CONFIDENCE_ALPHA ** (1 / total);

  let logCoefficient = 0;
  for (let index = 1; index <= successes; index++) {
    logCoefficient += Math.log(total - successes + index) - Math.log(index);
  }

  let lower = 0;
  let upper = 1;
  for (let step = 0; step < CONFIDENCE_SEARCH_STEPS; step++) {
    const probability = (lower + upper) / 2;
    const logProbability = Math.log(probability);
    const logComplement = Math.log1p(-probability);
    let logMass = logCoefficient + successes * logProbability + (total - successes) * logComplement;
    let tail = Math.exp(logMass);
    for (let observed = successes; observed < total; observed++) {
      logMass += Math.log(total - observed) - Math.log(observed + 1) + logProbability - logComplement;
      tail += Math.exp(logMass);
    }
    if (tail < CONFIDENCE_ALPHA) lower = probability;
    else upper = probability;
  }
  return (lower + upper) / 2;
}

function formatEstimate(value: number | null, successes: number, total: number): [string, string] {
  return value === null || total === 0
    ? ['-', '-']
    : [`${percentText(value)} (${total})`, percentText(lowerConfidenceBound(successes, total))];
}

function statusSummary(rows: readonly ScorecardRow[]): string {
  const counts: Record<string, number> = Object.fromEntries(STATUS_ORDER.map((status) => [status, 0]));
  for (const row of rows) counts[row.status]++;
  const parts = [`${counts.measured} measured`];
  if (counts.provisional > 0) parts.push(`${counts.provisional} provisional`);
  parts.push(`${counts.thin} thin`, `${counts.unmeasured} unmeasured`);
  if (counts['not-scanned'] > 0) parts.push(`${counts['not-scanned']} not-scanned`);
  return `${rows.length} rules: ${parts.join(', ')}`;
}

function pooledPrecisionSummary(rows: readonly ScorecardRow[]): string {
  let truePositives = 0;
  let total = 0;
  for (const { tp, fp } of rows) {
    truePositives += tp;
    total += tp + fp;
  }
  if (total === 0) return 'Pooled labelled precision: - (no labelled TP or FP)';
  const precision = percentText(truePositives / total);
  return `Pooled labelled precision: ${precision} (${total}), 95% lower bound ${percentText(lowerConfidenceBound(truePositives, total))}`;
}

function formatCoverageSection(
  repoNames: readonly string[],
  scanned: readonly string[],
  partial?: Readonly<Record<string, readonly string[]>>,
  partialStandalone: readonly string[] = [],
): string[] {
  const scannedSet = new Set(scanned);
  const lines = [
    '## Corpus coverage & legend',
    '',
    `Manifest repositories: ${repoNames.length}`,
    '',
    '| Checker | Scanned | Skipped / Not Scanned |',
    '| --- | ---: | --- |',
  ];
  for (const pillar of Object.keys(PILLARS)) {
    const present = repoNames.filter((name) => scannedSet.has(`${name}.${pillar}`));
    const missing = repoNames.filter((name) => !scannedSet.has(`${name}.${pillar}`));
    const note =
      missing.length === 0
        ? 'none'
        : missing.length === repoNames.length
          ? 'all (checker not scanned in stored scores.json)'
          : missing.join(', ');
    lines.push(`| ${pillar} | ${present.length}/${repoNames.length} | ${note} |`);
  }
  const partiallyScanned = Object.entries(partial ?? {});
  if (partiallyScanned.length) {
    lines.push(
      '',
      'Scanned counts include partial runs. Findings and labels in the skipped files are outside the scores.',
    );
    for (const [unit, files] of partiallyScanned) {
      const scope = unit.endsWith('.maint')
        ? ' Cross-file rules are unmeasured.'
        : partialStandalone.includes(unit)
          ? ' Only `swallowed-error` was measured.'
          : '';
      lines.push(`- ${unit} skipped ${files.length} ${files.length === 1 ? 'file' : 'files'}.${scope}`);
    }
  }
  lines.push(
    '',
    '- **TP / FP / Missed**: reviewed true positives, reviewed false positives, and known misses recorded in the saved `bench/corpus/scores.json` snapshot. The ratios are **Precision** (`TP / (TP + FP)`) and **Recall** (`TP / (TP + Missed)`). Unreviewed findings and unknown misses are outside these denominators.',
    '- **Precision (n) / Recall (n)** show the active sample sizes. The adjacent columns use exact one-sided 95% binomial lower bounds, displayed as whole percentages. The selected examples help compare results on this corpus. Population-level confidence would require independent, representative sampling.',
    '- **Labels**: hand-labelled examples covered by this snapshot, including historical FPs that have since been fixed.',
    `- **Status**: \`measured\` means at least ${MEASURED_LABEL_COUNT} labels and a 95% lower bound for precision at or above the ${percentText(PRECISION_FLOOR)} floor before rounding.`,
    `- \`provisional\` means at least ${MEASURED_LABEL_COUNT} labels with either a lower bound below the floor or no labelled TP or FP to estimate precision.`,
    `- \`thin\` means 1-${MEASURED_LABEL_COUNT - 1} labels, and \`unmeasured\` means no labels.`,
    '- `not-scanned` means the checker did not run in `scores.json`.',
  );
  return lines;
}

function formatScorecard(
  scorecard: Record<string, ScorecardRow[]>,
  coverage?: {
    repoNames: readonly string[];
    scanned: readonly string[];
    partial?: Readonly<Record<string, readonly string[]>>;
    partialStandalone?: readonly string[];
  },
): string {
  const header =
    '| Rule | Impact | TP | FP | Missed | Labels | Precision (n) | Precision 95% lower | Recall (n) | Recall 95% lower | Fix | Status |';
  const divider = '| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- | --- |';
  const sections = Object.entries(scorecard).map(([pillar, rows]) => {
    const lines = [...rows].sort(compareScorecardRows).map((row) => {
      const cells: (string | number)[] = [
        row.ruleId,
        row.impact,
        row.tp,
        row.fp,
        row.missed,
        row.labels,
        ...formatEstimate(row.precision, row.tp, row.tp + row.fp),
        ...formatEstimate(row.recall, row.tp, row.tp + row.missed),
        row.hasFix ? 'yes' : 'no',
        row.status,
      ];
      return `| ${cells.join(' | ')} |`;
    });
    return [
      `## ${pillar}`,
      '',
      statusSummary(rows),
      '',
      pooledPrecisionSummary(rows),
      '',
      header,
      divider,
      ...lines,
    ].join('\n');
  });
  const intro = coverage
    ? formatCoverageSection(coverage.repoNames, coverage.scanned, coverage.partial, coverage.partialStandalone).join(
        '\n',
      )
    : null;
  return ['# Rule scorecard', ...(intro ? [intro] : []), ...sections].join('\n\n') + '\n';
}

function formatScorecardFile(scorecardPath: string): void {
  const prettier = spawnSync(process.execPath, [PRETTIER_BIN, '--write', scorecardPath], { encoding: 'utf8' });
  if (prettier.status !== 0) throw new Error(`prettier failed on the scorecard: ${prettier.stderr}`);
}

export {
  PILLARS,
  registeredRules,
  fixRuleIds,
  classifyStatus,
  buildScorecard,
  formatCoverageSection,
  formatScorecard,
  formatScorecardFile,
};
export type { LabelCounts };
