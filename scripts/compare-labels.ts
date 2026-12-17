// Compares two independent label files for the same sample and lists the disagreements for adjudication.
// It also reports Cohen's kappa per pillar over the sites both labellers judged, on the three-level judgement
// of bench/corpus/README.md: tp (actionable), low-value (true but not worth acting on, `useful: false`) and fp.
// Usage: node dist/scripts/compare-labels.js <labels-a.json> <labels-b.json> [--json]
import fs from 'node:fs';
import path from 'node:path';
import { compareText } from '../lib/shared/system/compare-text.js';
import { occurrenceKey, occurrenceKeys } from './score-corpus-identity.js';

export interface SampleLabel {
  /** Present in cross-repo samples such as the gold set; part of the site key when set. */
  repo?: string;
  pillar: string;
  ruleId: string;
  file: string;
  line: number;
  /** Which label of its site this is (2, 3, ...) when a line holds several; otherwise taken from file order. */
  occurrence?: number;
  verdict: string;
  /** false marks a true finding nobody would act on. */
  useful?: boolean;
  note?: string;
}

export type Judgement = 'tp' | 'low-value' | 'fp';

export interface Agreement {
  /** Sites judged by both labellers. */
  sites: number;
  observedAgreement: number | null;
  /** Null when there are no shared sites or chance agreement is total (both used one category only). */
  kappa: number | null;
}

interface Disagreement {
  site: string;
  verdictA: string | null;
  verdictB: string | null;
  judgementA: Judgement | null;
  judgementB: Judgement | null;
}

interface Comparison {
  sites: number;
  /** Sites with the same three-level judgement, the measure kappa corrects for chance. */
  agreed: number;
  agreementRate: number | null;
  /** Share of sites with the same raw verdict string; tp and missed differ here but not in judgement. */
  rawVerdictAgreementRate: number | null;
  disagreements: Disagreement[];
  kappa: { overall: Agreement; byPillar: Record<string, Agreement> };
}

const siteKey = ({ repo, pillar, ruleId, file, line }: SampleLabel): string =>
  `${repo ? `${repo} ` : ''}${pillar}/${ruleId} ${file}:${line}`;

// Two labels at one site are two findings on that line. A label without an explicit occurrence takes its place in
// file order, so the nth label of a site in one file pairs with the nth in the other and every count sees it once.
function keyed(labels: readonly SampleLabel[]): Map<string, SampleLabel> {
  const implicit = labels.filter(({ occurrence }) => occurrence === undefined);
  const implicitKeys = occurrenceKeys(implicit, siteKey);
  return new Map([
    ...implicit.map((label, index) => [implicitKeys[index], label] as const),
    ...labels
      .filter(({ occurrence }) => occurrence !== undefined)
      .map((label) => [occurrenceKey(siteKey(label), label.occurrence ?? 1), label] as const),
  ]);
}

/** "missed" and "tp" differ in whether Loadwise reported the site, not in the human judgement of it. */
export function judgement({ verdict, useful }: Pick<SampleLabel, 'verdict' | 'useful'>): Judgement {
  if (verdict === 'fp') return 'fp';
  return useful === false ? 'low-value' : 'tp';
}

const round = (value: number) => Number(value.toFixed(4));

export function cohensKappa(pairs: readonly (readonly [string, string])[]): Agreement {
  if (!pairs.length) return { sites: 0, observedAgreement: null, kappa: null };
  const total = pairs.length;
  const observed = pairs.filter(([first, second]) => first === second).length / total;
  // Integer counts: summing 1/total shares drifts, and a single-category sample must give null, not 1.
  const countsA = new Map<string, number>();
  const countsB = new Map<string, number>();
  for (const [first, second] of pairs) {
    countsA.set(first, (countsA.get(first) ?? 0) + 1);
    countsB.set(second, (countsB.get(second) ?? 0) + 1);
  }
  const chanceProducts = [...countsA].reduce((sum, [category, count]) => sum + count * (countsB.get(category) ?? 0), 0);
  const totalProducts = total * total;
  const chance = chanceProducts / totalProducts;
  const kappa = chanceProducts === totalProducts ? null : round((observed - chance) / (1 - chance));
  return { sites: total, observedAgreement: round(observed), kappa };
}

function judgementPairs(labelsA: readonly SampleLabel[], labelsB: readonly SampleLabel[]) {
  const byKeyB = keyed(labelsB);
  return [...keyed(labelsA)].flatMap(([key, label]) => {
    const other = byKeyB.get(key);
    return other ? [{ pillar: label.pillar, pair: [judgement(label), judgement(other)] as const }] : [];
  });
}

export function kappaByPillar(labelsA: readonly SampleLabel[], labelsB: readonly SampleLabel[]): Comparison['kappa'] {
  const pairs = judgementPairs(labelsA, labelsB);
  const pillars = [...new Set(pairs.map(({ pillar }) => pillar))].sort(compareText);
  return {
    overall: cohensKappa(pairs.map(({ pair }) => pair)),
    byPillar: Object.fromEntries(
      pillars.map((pillar) => [
        pillar,
        cohensKappa(pairs.filter((entry) => entry.pillar === pillar).map(({ pair }) => pair)),
      ]),
    ),
  };
}

const rate = (count: number, total: number) => (total ? round(count / total) : null);

/**
 * Disagreements use the same three-level judgement as kappa, so a site that differs only in `useful` is listed
 * for adjudication. A site labelled by only one labeller counts as a disagreement (null on the other side).
 */
export function compareLabels(labelsA: readonly SampleLabel[], labelsB: readonly SampleLabel[]): Comparison {
  const byKeyA = keyed(labelsA);
  const byKeyB = keyed(labelsB);
  const sites = [...new Set([...byKeyA.keys(), ...byKeyB.keys()])].sort(compareText);
  const disagreements: Disagreement[] = [];
  let sameRawVerdict = 0;
  for (const site of sites) {
    const labelA = byKeyA.get(site);
    const labelB = byKeyB.get(site);
    if (labelA && labelB && labelA.verdict === labelB.verdict) sameRawVerdict++;
    const judgementA = labelA ? judgement(labelA) : null;
    const judgementB = labelB ? judgement(labelB) : null;
    if (judgementA !== judgementB)
      disagreements.push({
        site,
        verdictA: labelA?.verdict ?? null,
        verdictB: labelB?.verdict ?? null,
        judgementA,
        judgementB,
      });
  }
  const agreed = sites.length - disagreements.length;
  return {
    sites: sites.length,
    agreed,
    agreementRate: rate(agreed, sites.length),
    rawVerdictAgreementRate: rate(sameRawVerdict, sites.length),
    disagreements,
    kappa: kappaByPillar(labelsA, labelsB),
  };
}

export function readLabelFile(file: string): SampleLabel[] {
  const parsed: unknown = JSON.parse(fs.readFileSync(file, 'utf8'));
  if (!Array.isArray(parsed)) throw new Error(`${file} is not a label array.`);
  return parsed;
}

function main(args: readonly string[]): number {
  const files = args.filter((arg) => !arg.startsWith('--'));
  if (files.length !== 2) {
    console.error('Usage: compare-labels <labels-a.json> <labels-b.json> [--json]');
    return 2;
  }
  const comparison = compareLabels(readLabelFile(files[0]), readLabelFile(files[1]));
  if (args.includes('--json')) {
    console.log(JSON.stringify(comparison, null, 2));
    return 0;
  }
  const percent = comparison.agreementRate === null ? '-' : `${(comparison.agreementRate * 100).toFixed(1)}%`;
  const rawPercent =
    comparison.rawVerdictAgreementRate === null ? '-' : `${(comparison.rawVerdictAgreementRate * 100).toFixed(1)}%`;
  console.log(`Agreement ${comparison.agreed}/${comparison.sites} (${percent}); raw verdict agreement ${rawPercent}`);
  for (const [pillar, agreement] of [
    ['overall', comparison.kappa.overall] as const,
    ...Object.entries(comparison.kappa.byPillar),
  ])
    console.log(`Cohen's kappa ${pillar}: ${agreement.kappa ?? '-'} on ${agreement.sites} shared sites`);
  for (const { site, judgementA, judgementB } of comparison.disagreements)
    console.log(`DISAGREE ${site}: A=${judgementA ?? 'unlabelled'} B=${judgementB ?? 'unlabelled'}`);
  return 0;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename)
  process.exitCode = main(process.argv.slice(2));
