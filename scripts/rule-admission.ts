// Default-output admission for performance, reliability and security rules. Pools the tp/fp labels of every
// holdout and blind-set repo and of the dev repos listed in bench/corpus/admission-pool.json (projects Loadwise was not tuned
// on) and admits a rule when the pool shows enough labelled sites, from enough repos, at a high enough precision
// and Wilson 95% lower bound. The result is committed as bench/corpus/rule-admission.json, and a test keeps it,
// the label files and the allowlist in lib/shared/review-first-rules.ts equal.
// Usage: node dist/scripts/rule-admission.js [--check | --from <reports-dir>]
// --check exits 1 when the committed report differs from a fresh computation instead of rewriting it.
// --from prints the evidence without the false positives that the corpus reports saved in that folder no longer show. It
// writes nothing: the committed report always comes from the labels alone.
import fs from 'node:fs';
import path from 'node:path';
import { packageRoot } from '../lib/shared/package-root.js';
import { readReviewedLabels } from './score-corpus-inputs.js';
import { wilsonInterval } from './score-corpus-intervals.js';
import { readFromDirectory } from './score-corpus-runner.js';

export const ADMISSION_POOL_FILE = 'bench/corpus/admission-pool.json';
export const RULE_ADMISSION_FILE = 'bench/corpus/rule-admission.json';
const DECIMALS = 4;

export interface AdmissionCriteria {
  minLabelledSites: number;
  minRepos: number;
  minPrecision: number;
  minLowerBound: number;
}

export interface AdmissionPool {
  holdoutLabels: string;
  /** Label folders of the blind sets under bench/corpus/blind, each holding one file per repo. */
  blindLabels: string[];
  devLabels: string;
  devRepos: string[];
  pillars: string[];
  criteria: AdmissionCriteria;
}

export interface RuleEvidence {
  rule: string;
  pillar: string;
  tp: number;
  n: number;
  repos: number;
  precision: number;
  lowerBound: number;
  admitted: boolean;
}

export interface RuleAdmissionReport {
  pool: string;
  criteria: AdmissionCriteria;
  rules: RuleEvidence[];
}

const round = (value: number) => Number(value.toFixed(DECIMALS));

export function readPool(root: string): AdmissionPool {
  return JSON.parse(fs.readFileSync(path.join(root, ADMISSION_POOL_FILE), 'utf8'));
}

function addLabelFolder(files: Map<string, string>, directory: string, prefix: string): void {
  for (const name of fs
    .readdirSync(directory)
    .filter((file) => file.endsWith('.json'))
    .sort())
    files.set(`${prefix}:${path.basename(name, '.json')}`, path.join(directory, name));
}

/** Every holdout and blind-set label file, and the listed dev repos' label files, keyed by a unique repo name. */
function poolLabelFiles(root: string, pool: AdmissionPool): Map<string, string> {
  const files = new Map<string, string>();
  addLabelFolder(files, path.join(root, pool.holdoutLabels), 'holdout');
  // The folder path keeps a repo labelled in two blind sets apart, like the holdout and dev prefixes do.
  for (const folder of pool.blindLabels) addLabelFolder(files, path.join(root, folder), folder);
  for (const repo of pool.devRepos) files.set(`dev:${repo}`, path.join(root, pool.devLabels, `${repo}.json`));
  return files;
}

export function isAdmitted(evidence: Omit<RuleEvidence, 'admitted'>, criteria: AdmissionCriteria): boolean {
  return (
    evidence.n >= criteria.minLabelledSites &&
    evidence.repos >= criteria.minRepos &&
    evidence.precision >= criteria.minPrecision &&
    evidence.lowerBound >= criteria.minLowerBound
  );
}

/**
 * Only tp and fp verdicts count; rules are sorted by pillar, then id. With `reportsDir`, a labelled false positive that a
 * complete saved scan of its repo no longer reports is left out. The reports must scan the commits the labels describe.
 */
export function computeRuleAdmission(root: string = packageRoot, reportsDir?: string): RuleAdmissionReport {
  const pool = readPool(root);
  const pillars = new Set(pool.pillars);
  const isFixed = reportsDir === undefined ? () => false : fixedSites(reportsDir);
  const reposByRule = new Map<string, Map<string, { tp: number; fp: number }>>();
  for (const [repo, file] of poolLabelFiles(root, pool)) {
    const repoName = path.basename(file, '.json');
    for (const label of readReviewedLabels(file)) {
      const { pillar, ruleId, verdict } = label;
      if (!pillars.has(pillar) || (verdict !== 'tp' && verdict !== 'fp')) continue;
      if (verdict === 'fp' && isFixed(repoName, label)) continue;
      const key = `${pillar}/${ruleId}`;
      let byRepo = reposByRule.get(key);
      if (!byRepo) reposByRule.set(key, (byRepo = new Map()));
      let counts = byRepo.get(repo);
      if (!counts) byRepo.set(repo, (counts = { tp: 0, fp: 0 }));
      counts[verdict]++;
    }
  }
  const rules = [...reposByRule]
    .map(([key, byRepo]): RuleEvidence => {
      const separator = key.indexOf('/');
      const pillar = key.slice(0, separator);
      const rule = key.slice(separator + 1);
      const counts = [...byRepo.values()];
      const tp = counts.reduce((sum, repoCounts) => sum + repoCounts.tp, 0);
      const n = counts.reduce((sum, repoCounts) => sum + repoCounts.tp + repoCounts.fp, 0);
      const evidence = {
        rule,
        pillar,
        tp,
        n,
        repos: byRepo.size,
        precision: tp / n,
        lowerBound: wilsonInterval(tp, n).lower,
      };
      const admitted = isAdmitted(evidence, pool.criteria);
      return { ...evidence, precision: round(evidence.precision), lowerBound: round(evidence.lowerBound), admitted };
    })
    .sort((a, b) => a.pillar.localeCompare(b.pillar) || a.rule.localeCompare(b.rule));
  return { pool: ADMISSION_POOL_FILE, criteria: pool.criteria, rules };
}

type ReviewedLabel = ReturnType<typeof readReviewedLabels>[number];

const siteOf = (ruleId: string, file: string, line: number) => [ruleId, file.replaceAll('\\', '/'), line].join('\0');

/** Tells which labelled sites a complete saved scan covered without reporting. Any other label is kept. */
function fixedSites(reportsDir: string): (repo: string, label: ReviewedLabel) => boolean {
  const scans = new Map<string, { reported: Set<string>; uncovered: Set<string> } | undefined>();
  return (repo, { pillar, ruleId, file, line }) => {
    const key = `${repo}.${pillar}`;
    if (!scans.has(key)) {
      const scan = readFromDirectory(reportsDir, repo, pillar);
      const scope = scan?.scope;
      scans.set(
        key,
        scan && !scan.incompleteReason
          ? {
              reported: new Set(scan.findings.map((found) => siteOf(found.ruleId, found.file, found.line))),
              uncovered: new Set([
                ...(scan.unparsedFiles ?? []),
                ...(scope?.mode === 'labelled' ? (scope.uncoveredFiles ?? []) : []),
              ]),
            }
          : undefined,
      );
    }
    const scan = scans.get(key);
    return scan !== undefined && !scan.uncovered.has(file) && !scan.reported.has(siteOf(ruleId, file, line));
  };
}

export function admittedRuleIds(report: RuleAdmissionReport): string[] {
  return report.rules.filter(({ admitted }) => admitted).map(({ rule }) => rule);
}

export const formatReport = (report: RuleAdmissionReport): string => JSON.stringify(report, null, 2) + '\n';

export function main(argv: readonly string[]): number {
  const [option, reportsDir] = argv;
  if (option === '--from' && reportsDir && argv.length === 2) {
    if (!fs.statSync(reportsDir, { throwIfNoEntry: false })?.isDirectory())
      throw new Error(`No saved reports folder: ${reportsDir}`);
    process.stdout.write(formatReport(computeRuleAdmission(packageRoot, reportsDir)));
    return 0;
  }
  if (argv.some((argument) => argument !== '--check'))
    throw new Error('Usage: rule-admission [--check | --from <reports-dir>]');
  const target = path.join(packageRoot, RULE_ADMISSION_FILE);
  const fresh = formatReport(computeRuleAdmission());
  const current = fs.existsSync(target) ? fs.readFileSync(target, 'utf8').replaceAll('\r\n', '\n') : '';
  if (argv.includes('--check')) {
    if (current === fresh) return 0;
    console.error(`${RULE_ADMISSION_FILE} is stale. Run: npm run bench:rule-admission`);
    return 1;
  }
  fs.writeFileSync(target, fresh);
  console.log(`Admitted: ${admittedRuleIds(JSON.parse(fresh)).join(', ') || 'none'}.`);
  return 0;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename)
  process.exitCode = main(process.argv.slice(2));
