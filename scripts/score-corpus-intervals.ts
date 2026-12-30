// Repo-clustered 95% intervals for labelled precision and recall.
// Labels cluster by repository: ten sites in one repo usually share one code idiom, so they carry less
// evidence than ten sites spread over ten repos. The interval is a Wilson score interval on the effective
// sample size n / deff, where the design effect deff compares the between-repo (ratio estimator) variance
// with the variance the same n would have if the sites were independent. With one repo the between-repo
// variance cannot be estimated, so the interval falls back to plain Wilson and `clusters` says so; decisions
// must require at least two clusters (rule-gate does).
// When every repo agrees completely (precision exactly 0 or 1) the observed between-repo variance is zero, which
// says nothing about how much one dominant repo is worth. The effective n is then capped at
// repos x the smallest repo's sites: balanced evidence keeps its full weight, while 50 sites in one repo plus 1 in
// another count as 2.
import type { LabelResult } from './score-corpus-metrics.js';

const Z_95 = 1.959964;
const DECIMALS = 4;

export interface ClusterCounts {
  tp: number;
  fp: number;
  missed: number;
}

/** Per rule key (`pillar/ruleId`), per repo, the labelled outcomes. */
export type RuleClusters = Record<string, Record<string, ClusterCounts>>;

export interface Interval {
  estimate: number;
  lower: number;
  upper: number;
  /** Labelled sites in the denominator. */
  n: number;
  /** Repos contributing at least one site. */
  clusters: number;
  /** n divided by the design effect; equals n when clustering adds no variance or cannot be estimated. */
  effectiveN: number;
}

export interface RuleIntervals {
  precision: Interval | null;
  recall: Interval | null;
}

interface Trials {
  successes: number;
  trials: number;
}

const round = (value: number) => Number(value.toFixed(DECIMALS));

/** Wilson score interval; `trials` may be fractional (an effective sample size). */
export function wilsonInterval(successes: number, trials: number, z = Z_95): { lower: number; upper: number } {
  if (trials <= 0) return { lower: 0, upper: 1 };
  const proportion = successes / trials;
  const zSquared = z * z;
  const denominator = 1 + zSquared / trials;
  const centre = proportion + zSquared / (2 * trials);
  const margin = z * Math.sqrt((proportion * (1 - proportion)) / trials + zSquared / (4 * trials * trials));
  return {
    lower: Math.max(0, (centre - margin) / denominator),
    upper: Math.min(1, (centre + margin) / denominator),
  };
}

function designEffect(clusters: readonly Trials[], proportion: number, total: number): number {
  const independentVariance = (proportion * (1 - proportion)) / total;
  if (clusters.length < 2 || independentVariance === 0) return 1;
  const squaredResiduals = clusters.reduce(
    (sum, { successes, trials }) => sum + (successes - proportion * trials) ** 2,
    0,
  );
  const clusteredVariance = (clusters.length / (clusters.length - 1)) * (squaredResiduals / (total * total));
  return Math.max(1, clusteredVariance / independentVariance);
}

function unanimousEffectiveN(clusters: readonly Trials[], total: number): number {
  if (clusters.length < 2) return total;
  return Math.min(total, clusters.length * Math.min(...clusters.map(({ trials }) => trials)));
}

/** Null when no cluster has a trial. */
export function clusteredInterval(clusters: readonly Trials[]): Interval | null {
  const populated = clusters.filter(({ trials }) => trials > 0);
  const total = populated.reduce((sum, { trials }) => sum + trials, 0);
  if (total === 0) return null;
  const successes = populated.reduce((sum, cluster) => sum + cluster.successes, 0);
  const proportion = successes / total;
  const effectiveN =
    proportion === 0 || proportion === 1
      ? unanimousEffectiveN(populated, total)
      : total / designEffect(populated, proportion, total);
  const { lower, upper } = wilsonInterval(proportion * effectiveN, effectiveN);
  return {
    estimate: round(proportion),
    lower: round(lower),
    upper: round(upper),
    n: total,
    clusters: populated.length,
    effectiveN: round(effectiveN),
  };
}

/** Same outcome rules as scoreUnits: a present non-fp label is a TP, an absent one is missed. */
export function ruleClusters(labelResults: readonly LabelResult[]): RuleClusters {
  const clusters: RuleClusters = {};
  for (const { repo, label, present, ambiguous } of labelResults) {
    if (ambiguous) continue;
    const byRepo = (clusters[`${label.pillar}/${label.ruleId}`] ??= {});
    const counts = (byRepo[repo] ??= { tp: 0, fp: 0, missed: 0 });
    if (label.verdict === 'fp') {
      if (present) counts.fp++;
    } else if (present) counts.tp++;
    else counts.missed++;
  }
  return clusters;
}

/** Sums the rule clusters of each pillar per repo, so the pillar interval is clustered by repo too. */
export function pillarClusters(clusters: RuleClusters, pillars: readonly string[]): RuleClusters {
  const totals: RuleClusters = Object.fromEntries(pillars.map((pillar) => [pillar, {}]));
  for (const [key, byRepo] of Object.entries(clusters)) {
    const pillarTotals = totals[key.split('/')[0]];
    if (!pillarTotals) continue;
    for (const [repo, { tp, fp, missed }] of Object.entries(byRepo)) {
      const counts = (pillarTotals[repo] ??= { tp: 0, fp: 0, missed: 0 });
      counts.tp += tp;
      counts.fp += fp;
      counts.missed += missed;
    }
  }
  return totals;
}

export function intervalsFor(clusters: RuleClusters): Record<string, RuleIntervals> {
  return Object.fromEntries(
    Object.entries(clusters).map(([key, byRepo]) => {
      const repos = Object.values(byRepo);
      return [
        key,
        {
          precision: clusteredInterval(repos.map(({ tp, fp }) => ({ successes: tp, trials: tp + fp }))),
          recall: clusteredInterval(repos.map(({ tp, missed }) => ({ successes: tp, trials: tp + missed }))),
        },
      ];
    }),
  );
}

export function formatInterval(interval: Interval | null): string {
  if (!interval) return '-';
  const percent = (value: number) => `${(value * 100).toFixed(0)}%`;
  return (
    `${percent(interval.estimate)} [${percent(interval.lower)}, ${percent(interval.upper)}] ` +
    `n=${interval.n} repos=${interval.clusters} effective n=${interval.effectiveN}`
  );
}
