// Human-adjudicated gold subset of the development labels.
// Draw: a deterministic sample stratified by rule (pillar/ruleId), FRACTION of each rule's labels and at least one,
// written to bench/corpus/gold/sample.json without verdicts or notes so the adjudicator judges blind.
// Agreement: joins bench/corpus/gold/adjudications.json (written by people, never generated) with the agent labels
// of the same sites and reports Cohen's kappa per pillar.
// Usage: node dist/scripts/gold-sample.js --draw [--fraction 0.12] [--seed <text>] [--force]
//        node dist/scripts/gold-sample.js --agreement [--json]
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { writeFileAtomic } from '../lib/shared/system/atomic-write.js';
import { packagePath } from '../lib/shared/package-root.js';
import { compareLabels } from './compare-labels.js';
import type { SampleLabel } from './compare-labels.js';
import { computeLabelDigest, readLabels, readManifest } from './score-corpus.js';
import type { Label } from './score-corpus-metrics.js';
import { occurrenceKey } from './score-corpus-identity.js';

const GOLD_DIR = packagePath('bench', 'corpus', 'gold');
const SAMPLE_PATH = path.join(GOLD_DIR, 'sample.json');
const ADJUDICATIONS_PATH = path.join(GOLD_DIR, 'adjudications.json');
const DEFAULT_FRACTION = 0.12;
const DEFAULT_SEED = 'loadwise-gold-v1';
const ADJUDICATED_VERDICTS = new Set(['tp', 'fp', 'missed']);

export interface GoldSite {
  repo: string;
  pillar: string;
  ruleId: string;
  file: string;
  line: number;
  /** Set to 2, 3, ... for the later labels of a line that holds several findings of one rule. */
  occurrence?: number;
  code?: string;
}

export interface GoldSample {
  seed: string;
  fraction: number;
  /** Digest of the label files the sample was drawn from. */
  labelDigest: string;
  sites: GoldSite[];
}

export interface Adjudication extends GoldSite {
  verdict: 'tp' | 'fp' | 'missed';
  useful?: boolean;
  adjudicator: string;
  /** YYYY-MM-DD. */
  date: string;
  note: string;
}

const baseKey = ({ repo, pillar, ruleId, file, line }: GoldSite) => `${repo} ${pillar}/${ruleId} ${file}:${line}`;
const siteKey = (site: GoldSite) => occurrenceKey(baseKey(site), site.occurrence ?? 1);

/** Each label of a repo as a gold site, numbering the later labels of a shared line. */
function labelSites(repo: string, labels: readonly Label[]): { label: Label; site: GoldSite }[] {
  const occurrences = new Map<string, number>();
  return labels.map((label) => {
    const { pillar, ruleId, file, line, code } = label;
    const site: GoldSite = { repo, pillar, ruleId, file, line };
    const occurrence = (occurrences.get(baseKey(site)) ?? 0) + 1;
    occurrences.set(baseKey(site), occurrence);
    return { label, site: { ...site, ...(occurrence > 1 && { occurrence }), ...(code && { code }) } };
  });
}
const ordinal = (first: string, second: string) => (first < second ? -1 : first > second ? 1 : 0);
const rank = (seed: string, site: GoldSite) =>
  createHash('sha256')
    .update(`${seed}\0${siteKey(site)}`)
    .digest('hex');

/** Stratified by rule; each stratum contributes round(fraction x size), at least one site. */
export function drawSample(labelsByRepo: Readonly<Record<string, readonly Label[]>>, fraction: number, seed: string) {
  const strata = new Map<string, GoldSite[]>();
  for (const [repo, labels] of Object.entries(labelsByRepo))
    for (const { site } of labelSites(repo, labels)) {
      const stratum = strata.get(`${site.pillar}/${site.ruleId}`) ?? [];
      stratum.push(site);
      strata.set(`${site.pillar}/${site.ruleId}`, stratum);
    }
  const sites = [...strata.values()].flatMap((stratum) => {
    const take = Math.max(1, Math.round(stratum.length * fraction));
    return stratum
      .map((site) => ({ site, order: rank(seed, site) }))
      .sort((first, second) => ordinal(first.order, second.order))
      .slice(0, take)
      .map(({ site }) => site);
  });
  return sites.sort((first, second) => ordinal(siteKey(first), siteKey(second)));
}

export function validateAdjudications(adjudications: readonly Adjudication[], sample: GoldSample): string[] {
  const sampled = new Set(sample.sites.map(siteKey));
  const seen = new Set<string>();
  const problems: string[] = [];
  for (const entry of adjudications) {
    const key = siteKey(entry);
    if (!sampled.has(key)) problems.push(`not in the gold sample: ${key}`);
    if (seen.has(key)) problems.push(`adjudicated twice: ${key}`);
    if (!ADJUDICATED_VERDICTS.has(entry.verdict)) problems.push(`verdict must be tp, fp or missed: ${key}`);
    if (entry.useful !== undefined && typeof entry.useful !== 'boolean')
      problems.push(`useful must be a boolean: ${key}`);
    if (!entry.adjudicator?.trim()) problems.push(`missing adjudicator: ${key}`);
    if (!/^\d{4}-\d{2}-\d{2}$/.test(entry.date ?? '')) problems.push(`date must be YYYY-MM-DD: ${key}`);
    seen.add(key);
  }
  return problems;
}

/** The agent labels of the sampled sites, keyed by repo so they compare with the adjudications. */
export function agentLabelsFor(sample: GoldSample, labelsByRepo: Readonly<Record<string, readonly Label[]>>) {
  const sampled = new Set(sample.sites.map(siteKey));
  return Object.entries(labelsByRepo).flatMap(([repo, labels]) =>
    labelSites(repo, labels)
      .filter(({ site }) => sampled.has(siteKey(site)))
      .map(({ label: { verdict, useful }, site: { pillar, ruleId, file, line, occurrence } }): SampleLabel => ({
        repo,
        pillar,
        ruleId,
        file,
        line,
        ...(occurrence && { occurrence }),
        verdict,
        ...(useful !== undefined && { useful }),
      })),
  );
}

function optionValue(argv: readonly string[], flag: string): string | undefined {
  const index = argv.indexOf(flag);
  return index === -1 ? undefined : argv[index + 1];
}

function readDevLabels() {
  const repoNames = readManifest().repos.map(({ name }) => name);
  const labelsByRepo = readLabels(repoNames);
  return { labelsByRepo, labelDigest: computeLabelDigest(labelsByRepo, repoNames) };
}

function draw(argv: readonly string[]): number {
  const fraction = Number(optionValue(argv, '--fraction') ?? DEFAULT_FRACTION);
  if (!Number.isFinite(fraction) || fraction <= 0 || fraction > 1) {
    console.error('--fraction must be in (0, 1].');
    return 1;
  }
  // Redrawing after adjudication began would orphan the human verdicts.
  if (fs.existsSync(SAMPLE_PATH) && !argv.includes('--force')) {
    console.error(`${SAMPLE_PATH} exists. Pass --force only before any adjudication has started.`);
    return 1;
  }
  const seed = optionValue(argv, '--seed') ?? DEFAULT_SEED;
  const { labelsByRepo, labelDigest } = readDevLabels();
  const sites = drawSample(labelsByRepo, fraction, seed);
  const sample: GoldSample = { seed, fraction, labelDigest, sites };
  fs.mkdirSync(GOLD_DIR, { recursive: true });
  writeFileAtomic(SAMPLE_PATH, JSON.stringify(sample, null, 2) + '\n');
  const total = Object.values(labelsByRepo).reduce((sum, labels) => sum + labels.length, 0);
  console.log(`Drew ${sites.length} of ${total} labels (${((sites.length / total) * 100).toFixed(1)}%).`);
  return 0;
}

function agreement(argv: readonly string[]): number {
  const sample: GoldSample = JSON.parse(fs.readFileSync(SAMPLE_PATH, 'utf8'));
  const adjudications: Adjudication[] = fs.existsSync(ADJUDICATIONS_PATH)
    ? JSON.parse(fs.readFileSync(ADJUDICATIONS_PATH, 'utf8'))
    : [];
  const problems = validateAdjudications(adjudications, sample);
  for (const problem of problems) console.error(problem);
  if (problems.length) return 1;
  const { labelsByRepo, labelDigest } = readDevLabels();
  if (labelDigest !== sample.labelDigest)
    console.error('Labels changed since the sample was drawn; agreement covers the current agent verdicts.');
  const comparison = compareLabels(agentLabelsFor(sample, labelsByRepo), adjudications);
  const summary = { adjudicated: adjudications.length, sampled: sample.sites.length, kappa: comparison.kappa };
  if (argv.includes('--json')) console.log(JSON.stringify(summary, null, 2));
  else {
    console.log(`Adjudicated ${summary.adjudicated} of ${summary.sampled} sampled sites.`);
    for (const [pillar, { sites, kappa }] of Object.entries({
      overall: comparison.kappa.overall,
      ...comparison.kappa.byPillar,
    }))
      console.log(`Agent vs human kappa ${pillar}: ${kappa ?? '-'} on ${sites} sites`);
  }
  return 0;
}

export function main(argv: readonly string[]): number {
  if (argv.includes('--draw')) return draw(argv);
  if (argv.includes('--agreement')) return agreement(argv);
  console.error('Usage: gold-sample --draw [--fraction 0.12] [--seed <text>] [--force] | --agreement [--json]');
  return 2;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename)
  process.exitCode = main(process.argv.slice(2));
