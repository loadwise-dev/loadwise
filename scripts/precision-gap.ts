// Per-rule gap between development and holdout precision, from two saved `score-corpus --json` outputs.
// Rules were tuned on the development corpus, so a dev estimate well above the holdout one marks a rule that is
// overfit to the dev labels. A rule is "overfit" only when the repo-clustered 95% intervals do not overlap and
// dev is higher; "insufficient-evidence" when either side has fewer than MIN_LABELLED_SITES labelled sites.
// Usage: node dist/scripts/precision-gap.js <dev-score.json> <holdout-score.json> [--json]
import fs from 'node:fs';
import path from 'node:path';
import { clusteredInterval } from './score-corpus-intervals.js';
import type { Interval } from './score-corpus-intervals.js';
import { MIN_LABELLED_SITES, repoCountsFromReport } from './rule-gate.js';
import type { RepoCounts, RuleCounts, ScorerReport } from './rule-gate.js';

export type GapVerdict = 'overfit' | 'consistent' | 'insufficient-evidence';

export interface RuleGap {
  rule: string;
  dev: Interval | null;
  holdout: Interval | null;
  /** Dev precision minus holdout precision; null when either side has no labelled site. */
  gap: number | null;
  verdict: GapVerdict;
}

function precisionInterval(repos: RepoCounts | undefined): Interval | null {
  if (!repos) return null;
  return clusteredInterval(Object.values(repos).map(({ tp, fp }: RuleCounts) => ({ successes: tp, trials: tp + fp })));
}

function verdictFor(dev: Interval | null, holdout: Interval | null): GapVerdict {
  if (!dev || !holdout || dev.n < MIN_LABELLED_SITES || holdout.n < MIN_LABELLED_SITES) return 'insufficient-evidence';
  return dev.lower > holdout.upper ? 'overfit' : 'consistent';
}

/** Largest gap first; rules without a gap last, by name. */
export function precisionGaps(devReport: ScorerReport, holdoutReport: ScorerReport): RuleGap[] {
  const dev = repoCountsFromReport(devReport);
  const holdout = repoCountsFromReport(holdoutReport);
  const rules = [...new Set([...Object.keys(dev), ...Object.keys(holdout)])];
  const gaps = rules.map((rule): RuleGap => {
    const devInterval = precisionInterval(dev[rule]);
    const holdoutInterval = precisionInterval(holdout[rule]);
    const gap =
      devInterval && holdoutInterval ? Number((devInterval.estimate - holdoutInterval.estimate).toFixed(4)) : null;
    return { rule, dev: devInterval, holdout: holdoutInterval, gap, verdict: verdictFor(devInterval, holdoutInterval) };
  });
  return gaps
    .filter(({ dev: devInterval, holdout: holdoutInterval }) => devInterval || holdoutInterval)
    .sort((first, second) => {
      if (first.gap === null || second.gap === null)
        return (first.gap === null ? 1 : 0) - (second.gap === null ? 1 : 0) || first.rule.localeCompare(second.rule);
      return second.gap - first.gap || first.rule.localeCompare(second.rule);
    });
}

const percent = (value: number) => `${Math.round(value * 100)}%`;
const describe = (interval: Interval | null) =>
  interval
    ? `${percent(interval.estimate)} [${percent(interval.lower)}, ${percent(interval.upper)}] n=${interval.n}`
    : '-';

function readReport(file: string): ScorerReport {
  const report: ScorerReport = JSON.parse(fs.readFileSync(file, 'utf8'));
  return report;
}

export function main(argv: readonly string[]): number {
  const files = argv.filter((arg) => !arg.startsWith('--'));
  if (files.length !== 2) {
    console.error('Usage: precision-gap <dev-score.json> <holdout-score.json> [--json]');
    return 2;
  }
  const gaps = precisionGaps(readReport(files[0]), readReport(files[1]));
  if (argv.includes('--json')) {
    console.log(JSON.stringify({ gaps }, null, 2));
    return 0;
  }
  for (const { rule, dev, holdout, gap, verdict } of gaps)
    console.log(
      `${rule.padEnd(52)} dev ${describe(dev).padEnd(26)} holdout ${describe(holdout).padEnd(26)} ` +
        `gap ${gap === null ? '-' : `${Math.round(gap * 100)} pts`} ${verdict}`,
    );
  const overfit = gaps.filter(({ verdict }) => verdict === 'overfit').length;
  console.log(`${overfit} rule(s) score clearly lower on the holdout than on the development corpus.`);
  return 0;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename)
  process.exitCode = main(process.argv.slice(2));
