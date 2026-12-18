// Finds the smallest subset of the development corpus that keeps every labelled (rule, verdict) and
// every detected framework covered by at least two repos (or by the only repo that has it).
// Usage: node dist/scripts/corpus-coverage.js [--corpus <checkouts>] [--timings <score-corpus --json output>]
//        [--json] [--keep-required <n>] [--ignore-singletons]
import fs from 'node:fs';
import path from 'node:path';
import { packagePath } from '../lib/shared/package-root.js';

export interface CoverageRepo {
  name: string;
  items: ReadonlySet<string>;
  costMs: number;
}

export interface CoverageSelection {
  keep: string[];
  drop: string[];
  /** Items that fewer repos than requested can provide, mapped to how many keep-set repos cover them. */
  shortfalls: Record<string, number>;
}

const DEFAULT_REDUNDANCY = 2;
const FRAMEWORK_PACKAGES: Readonly<Record<string, string>> = {
  next: 'next',
  react: 'react',
  vue: 'vue',
  '@angular/core': 'angular',
  svelte: 'svelte',
  express: 'express',
  fastify: 'fastify',
  '@nestjs/core': 'nestjs',
  koa: 'koa',
  '@prisma/client': 'prisma',
  typeorm: 'typeorm',
  'drizzle-orm': 'drizzle',
  mongoose: 'mongoose',
  knex: 'knex',
  sequelize: 'sequelize',
  graphql: 'graphql',
  '@trpc/server': 'trpc',
  hono: 'hono',
  '@remix-run/react': 'remix',
  nuxt: 'nuxt',
  vite: 'vite',
  'react-native': 'react-native',
  electron: 'electron',
  'solid-js': 'solid',
  preact: 'preact',
  redux: 'redux',
  zustand: 'zustand',
  'next-auth': 'next-auth',
  stripe: 'stripe',
};
const SUBPACKAGE_FOLDERS = ['apps', 'packages'];

function countCoverage(repos: readonly CoverageRepo[], item: string): number {
  return repos.filter((repo) => repo.items.has(item)).length;
}

// Greedy set multicover weighted by scan cost, then a pruning pass so no kept repo is redundant.
export function selectKeepSet(
  repos: readonly CoverageRepo[],
  redundancy = DEFAULT_REDUNDANCY,
  ignoreSingletons = false,
): CoverageSelection {
  const allItems = new Set(repos.flatMap((repo) => [...repo.items]));
  // Items only one repo has force that repo into the set, so dropping them is the lever for a small subset.
  if (ignoreSingletons) for (const item of allItems) if (countCoverage(repos, item) < 2) allItems.delete(item);
  const required = new Map([...allItems].map((item) => [item, Math.min(redundancy, countCoverage(repos, item))]));
  const kept = new Set<string>();
  const deficit = (item: string, keptNames: ReadonlySet<string>) =>
    Math.max(
      0,
      (required.get(item) ?? 0) - repos.filter((repo) => keptNames.has(repo.name) && repo.items.has(item)).length,
    );
  const gainOf = (repo: CoverageRepo) => [...repo.items].filter((item) => deficit(item, kept) > 0).length;

  while ([...allItems].some((item) => deficit(item, kept) > 0)) {
    const candidates = repos.filter((repo) => !kept.has(repo.name) && gainOf(repo) > 0);
    if (!candidates.length) break;
    const ratio = (repo: CoverageRepo) => gainOf(repo) / Math.max(repo.costMs, 1);
    candidates.sort((a, b) => ratio(b) - ratio(a) || a.name.localeCompare(b.name));
    kept.add(candidates[0].name);
  }

  const satisfied = (keptNames: ReadonlySet<string>) => [...allItems].every((item) => deficit(item, keptNames) === 0);
  const byCostDescending = repos.filter((repo) => kept.has(repo.name)).sort((a, b) => b.costMs - a.costMs);
  for (const repo of byCostDescending) {
    const without = new Set(kept);
    without.delete(repo.name);
    if (satisfied(without)) kept.delete(repo.name);
  }

  const shortfalls: Record<string, number> = {};
  for (const item of allItems) {
    const covered = countCoverage(
      repos.filter((repo) => kept.has(repo.name)),
      item,
    );
    if (covered < Math.min(redundancy, countCoverage(repos, item))) shortfalls[item] = covered;
  }
  const names = repos.map((repo) => repo.name);
  return { keep: names.filter((name) => kept.has(name)), drop: names.filter((name) => !kept.has(name)), shortfalls };
}

interface LabelledRepo extends CoverageRepo {
  labelCount: number;
}

interface Label {
  pillar: string;
  ruleId: string;
  verdict: string;
}

function readJson<Value>(file: string): Value {
  const parsed: Value = JSON.parse(fs.readFileSync(file, 'utf8'));
  return parsed;
}

function detectFrameworks(repoDir: string): Set<string> {
  const manifests = [path.join(repoDir, 'package.json')];
  for (const folder of SUBPACKAGE_FOLDERS) {
    const folderPath = path.join(repoDir, folder);
    if (!fs.existsSync(folderPath)) continue;
    for (const entry of fs.readdirSync(folderPath, { withFileTypes: true }))
      if (entry.isDirectory()) manifests.push(path.join(folderPath, entry.name, 'package.json'));
  }
  const frameworks = new Set<string>();
  for (const manifest of manifests.filter((file) => fs.existsSync(file))) {
    const parsed = readJson<Record<string, Record<string, string> | undefined>>(manifest);
    const dependencies = { ...parsed.dependencies, ...parsed.devDependencies, ...parsed.peerDependencies };
    for (const [packageName, framework] of Object.entries(FRAMEWORK_PACKAGES))
      if (packageName in dependencies) frameworks.add(framework);
  }
  return frameworks;
}

function scanCostByRepo(timingsFile: string | undefined): Map<string, number> {
  const costs = new Map<string, number>();
  if (!timingsFile) return costs;
  const { timings = [] } = readJson<{ timings?: { repo: string; ms: number }[] }>(timingsFile);
  for (const { repo, ms } of timings) costs.set(repo, (costs.get(repo) ?? 0) + ms);
  return costs;
}

function optionValue(argv: readonly string[], flag: string): string | undefined {
  const index = argv.indexOf(flag);
  return index === -1 ? undefined : argv[index + 1];
}

function loadRepos(corpusDir: string, checkouts: string, timingsFile?: string): LabelledRepo[] {
  const { repos } = readJson<{ repos: { name: string }[] }>(path.join(corpusDir, 'manifest.json'));
  const costs = scanCostByRepo(timingsFile);
  return repos.map(({ name }) => {
    const labelFile = path.join(corpusDir, 'labels', `${name}.json`);
    const labels = fs.existsSync(labelFile) ? readJson<Label[]>(labelFile) : [];
    const items = new Set(labels.map(({ pillar, ruleId, verdict }) => `rule:${pillar}/${ruleId}:${verdict}`));
    const repoDir = path.join(checkouts, name);
    if (fs.existsSync(repoDir)) for (const framework of detectFrameworks(repoDir)) items.add(`framework:${framework}`);
    return { name, items, costMs: costs.get(name) ?? 0, labelCount: labels.length };
  });
}

// Items this repo shares with at most one other repo: losing it leaves them with one covering repo or none.
function contributionOf(repo: LabelledRepo, repos: readonly CoverageRepo[]) {
  const others = repos.filter((other) => other.name !== repo.name);
  const soleItems = [...repo.items].filter((item) => countCoverage(others, item) === 0);
  const thinItems = [...repo.items].filter((item) => countCoverage(others, item) === 1);
  return {
    repo: repo.name,
    labels: repo.labelCount,
    minutes: Number((repo.costMs / 60000).toFixed(1)),
    soleItems,
    thinItems: thinItems.length,
  };
}

const minutes = (ms: number) => (ms / 60000).toFixed(1);

export function main(argv: readonly string[]): number {
  const corpusDir = packagePath('bench', 'corpus');
  const checkouts = path.resolve(optionValue(argv, '--corpus') ?? path.join(packagePath(), '..', 'loadwise-corpus'));
  const redundancy = Number(optionValue(argv, '--keep-required') ?? DEFAULT_REDUNDANCY);
  const repos = loadRepos(corpusDir, checkouts, optionValue(argv, '--timings'));
  const selection = selectKeepSet(repos, redundancy, argv.includes('--ignore-singletons'));
  const cost = (names: readonly string[]) =>
    repos.filter((repo) => names.includes(repo.name)).reduce((sum, repo) => sum + repo.costMs, 0);
  const keptRepos = repos.filter((repo) => selection.keep.includes(repo.name));
  const lostItems = [...new Set(repos.flatMap((repo) => [...repo.items]))].filter(
    (item) => !keptRepos.some((repo) => repo.items.has(item)),
  );
  const result = {
    ...selection,
    labelsLost: repos
      .filter((repo) => selection.drop.includes(repo.name))
      .reduce((sum, repo) => sum + repo.labelCount, 0),
    itemsLost: lostItems,
    contributions: repos.map((repo) => contributionOf(repo, repos)),
    keepMinutes: Number(minutes(cost(selection.keep))),
    dropMinutes: Number(minutes(cost(selection.drop))),
  };
  if (argv.includes('--json')) console.log(JSON.stringify(result, null, 2));
  else {
    console.log(`keep (${result.keep.length}, ${result.keepMinutes} min): ${result.keep.join(', ')}`);
    console.log(`drop (${result.drop.length}, ${result.dropMinutes} min saved): ${result.drop.join(', ')}`);
    console.log(
      `labels in dropped repos: ${result.labelsLost}; items no kept repo covers: ${lostItems.join(', ') || 'none'}`,
    );
    console.log(`${Object.keys(selection.shortfalls).length} items have fewer than ${redundancy} covering repos.`);
  }
  return 0;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename)
  process.exitCode = main(process.argv.slice(2));
