// Turn pinned checkouts or saved reports into the same set of scoreable checker results.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { packageRoot } from '../lib/shared/package-root.js';
import { runGit } from '../lib/shared/system/git.js';
import type { ScoreOptions } from './score-corpus-args.js';
import { readEvidence, runtimeDigest, saveEvidence } from './score-corpus-evidence.js';
import type { Provenance, Producer } from './score-corpus-evidence.js';
import { resolveUnitFile } from './score-corpus-metrics.js';
import type { Label, ScanUnit } from './score-corpus-metrics.js';
import {
  partitionRepos,
  readFromDirectory,
  runLoadwiseCombinedAsync,
  runLoadwisePillarAsync,
  runTiered,
  STANDALONE_RELIABILITY_RULE,
} from './score-corpus-runner.js';
import type { CorpusRepo, UnitOutput } from './score-corpus-runner.js';
import type { UnitTiming } from './score-corpus-timings.js';
import { selectLabelledScope } from './score-corpus-scope.js';
import type { RepoScope } from './score-corpus-scope.js';

const GIT_TIMEOUT_MS = 30 * 1000;

export function gitHead(repoDir: string): string | null {
  const result = runGit(repoDir, ['rev-parse', 'HEAD'], { timeoutMs: GIT_TIMEOUT_MS });
  return result.ok ? result.stdout.trim() : null;
}

// Replays have no checkout of their own; line hashes are only trustworthy on the exact pinned commit.
function replayCheckoutCandidates(corpusDir: string, name: string): string[] {
  return [path.join(corpusDir, name), path.join(corpusDir, '..', 'loadwise-holdout-blind', name)];
}

function findPinnedCheckout(commit: string, candidates: readonly string[]): string | undefined {
  return candidates.find((candidate) => fs.existsSync(candidate) && gitHead(candidate) === commit);
}

function checkoutState(repoDir: string): 'clean' | 'modified' | 'unavailable' {
  const result = runGit(
    repoDir,
    [
      '-c',
      'core.longpaths=true',
      '--no-optional-locks',
      'status',
      '--porcelain=v1',
      '--untracked-files=normal',
      '--ignored',
      '--ignore-submodules=none',
    ],
    { timeoutMs: GIT_TIMEOUT_MS },
  );
  if (!result.ok) return 'unavailable';
  return result.stdout === '' ? 'clean' : 'modified';
}

function verifyCheckoutAfterScan(repoDir: string, { name, commit }: CorpusRepo): void {
  const head = gitHead(repoDir);
  if (!head) throw new Error('Could not verify HEAD after scanning: ' + name);
  const state = head === commit ? checkoutState(repoDir) : 'modified';
  if (state === 'unavailable') throw new Error('Could not verify Git status after scanning: ' + name);
  if (state === 'modified') throw new Error('Corpus checkout changed during scanning: ' + name);
}

interface CollectionRequest {
  options: ScoreOptions;
  repos: readonly CorpusRepo[];
  source: Producer;
  pillars: readonly string[];
  heavyConcurrency?: number;
  labelsByRepo?: Readonly<Record<string, readonly Label[]>>;
  scopeExclusions?: ReadonlySet<string>;
}

export async function collectUnits({
  options,
  repos,
  source,
  pillars,
  heavyConcurrency,
  labelsByRepo = {},
  scopeExclusions = new Set(),
}: CollectionRequest): Promise<{
  units: ScanUnit[];
  skipped: string[];
  timings: UnitTiming[];
  schedule: string;
  allReposScheduled: boolean;
  failedChecks: boolean;
  scopes?: Record<string, RepoScope>;
  evidence?: Provenance;
  engines: Record<string, string>;
  /** Repos with line-hashed labels but no checkout at the pin, so their hash fallback could not be checked. */
  unverifiableHashes: string[];
}> {
  const requestedLoadwiseDir = path.resolve(options.loadwise ?? packageRoot);
  const loadwiseDir = fs.existsSync(requestedLoadwiseDir)
    ? fs.realpathSync(requestedLoadwiseDir)
    : requestedLoadwiseDir;
  const corpusDir = path.resolve(options.corpus ?? path.join(loadwiseDir, '..', 'loadwise-corpus'));
  const concurrency =
    options.concurrency === undefined ? Math.min(4, os.cpus().length || 2) : Number(options.concurrency);
  const recorded = options.from ? readEvidence(path.resolve(options.from)) : undefined;
  const schedule = recorded?.schedule ?? `concurrency ${concurrency}, heavy ${heavyConcurrency ?? 'after the others'}`;
  const saveReportsDir = options['save-reports'] ? path.resolve(options['save-reports']) : undefined;
  if (saveReportsDir) {
    // Claim the final directory exclusively, so a different run cannot supply any report bytes.
    fs.mkdirSync(path.dirname(saveReportsDir), { recursive: true });
    fs.mkdirSync(saveReportsDir);
  }
  const units: ScanUnit[] = [];
  const skipped: string[] = [];
  const eligible: CorpusRepo[] = [];
  const pins: Record<string, string> = {};
  const engines: Record<string, string> = {};
  const repositoryPaths = new Map<string, string>();
  const repoPath = (name: string) => repositoryPaths.get(name) ?? path.join(corpusDir, name);
  for (const repo of repos) {
    const repoDir = path.join(corpusDir, repo.name);
    const head = options.from ? recorded?.pins[repo.name] : gitHead(repoDir);
    if ((!options.from || recorded) && head !== repo.commit) {
      skipped.push(`${repo.name}: HEAD ${head ?? 'unavailable'} differs from pin ${repo.commit}`);
      continue;
    }
    // A replay can only verify what was captured before the original scan.
    if (!options.from && (options.strict || saveReportsDir)) {
      const state = checkoutState(repoDir);
      if (state !== 'clean') {
        const reason =
          state === 'unavailable' ? 'could not verify Git status' : 'modified or untracked files, or ignored files';
        skipped.push(`${repo.name}: ${reason}`);
        continue;
      }
    }
    if (head) pins[repo.name] = head;
    if (!options.from) repositoryPaths.set(repo.name, fs.realpathSync(repoDir));
    eligible.push(repo);
  }
  const pinnedSources = new Map<string, { sourceDir: string; sourceCommit: string }>();
  for (const { name, commit } of eligible) {
    const sourceDir = options.from
      ? findPinnedCheckout(commit, replayCheckoutCandidates(corpusDir, name))
      : repoPath(name);
    if (sourceDir) pinnedSources.set(name, { sourceDir, sourceCommit: commit });
  }
  const unverifiableHashes = eligible
    .map(({ name }) => name)
    .filter((name) => !pinnedSources.has(name) && (labelsByRepo[name] ?? []).some(({ code }) => code));
  const outputs: UnitOutput[] = [];
  const timings: UnitTiming[] = [];
  let scopes: Record<string, RepoScope> | undefined = recorded?.scope ? { ...recorded.scope } : undefined;
  if (options['labelled-scope'] && !options.from) {
    scopes = Object.fromEntries(
      eligible.map(({ name }) => [
        name,
        selectLabelledScope(
          repoPath(name),
          (labelsByRepo[name] ?? []).map(({ file }) => file),
          scopeExclusions.has(name),
        ),
      ]),
    );
  }

  if (options.from) {
    const fromDir = path.resolve(options.from);
    for (const { name } of eligible) {
      for (const pillar of pillars) {
        outputs.push({
          name,
          pillar,
          scan: readFromDirectory(
            fromDir,
            name,
            pillar,
            recorded ? recorded.reports[name + '.' + pillar] || null : undefined,
          ),
        });
      }
    }
  } else if (options['per-pillar']) {
    const { light, heavy } = partitionRepos(eligible);
    const runPillar = (name: string, pillar: string) =>
      runLoadwisePillarAsync({
        loadwiseDir,
        repoDir: repoPath(name),
        repoName: name,
        pillar,
        saveReportsDir,
        scope: scopes?.[name],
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
              repoDir: repoPath(name),
              repoName: name,
              saveReportsDir,
              pillars,
              scope: scopes?.[name],
            }),
      );
    const settled = await runTiered(makeCombinedTasks(light), makeCombinedTasks(heavy), concurrency, heavyConcurrency);
    for (const { outputs: repoOutputs, timing } of settled) {
      outputs.push(...repoOutputs);
      timings.push(timing);
    }
  }

  if (!options.from && (options.strict || saveReportsDir) && eligible.length) {
    for (const repo of eligible) verifyCheckoutAfterScan(repoPath(repo.name), repo);
    const head = gitHead(loadwiseDir);
    if (source.commit && !head) throw new Error('Could not verify Loadwise HEAD after scanning.');
    if (head !== source.commit || runtimeDigest(loadwiseDir, packageRoot) !== source.runtimeDigest)
      throw new Error('Loadwise changed during scanning. Rebuild and repeat the measurement.');
  }

  // Reports saved without corpus-run.json still carry their scope.
  for (const { name, scan } of outputs) {
    if (options.from && scan?.scope) (scopes ??= {})[name] ??= scan.scope;
  }
  for (const { name, pillar, scan } of outputs) {
    if (!scan || scan.incompleteReason) {
      skipped.push(`${name}.${pillar}: ${scan?.incompleteReason ?? 'no scan output'}`);
      continue;
    }
    const unit: ScanUnit = {
      repo: name,
      pillar,
      findings: scan.findings,
      ...pinnedSources.get(name),
    };
    if (scan.engine || pillar === 'maint') engines[name + '.' + pillar] = scan.engine ?? 'maint';
    const paths = {
      repo: name,
      pillar,
      workingDir: scan.savedPaths?.workingDir ?? loadwiseDir,
      repoDir: scan.savedPaths?.repoDir ?? repoPath(name),
      legacyReplay: Boolean(options.from && !scan.savedPaths),
    };
    const resolveFile = (file: string) => resolveUnitFile(file, paths);
    if (!scan.unparsedFiles) {
      units.push(options.from && !scan.savedPaths ? unit : { ...unit, resolveFile });
      continue;
    }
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
  const evidence = options.from
    ? recorded
    : { ...source, pins, engines, timings, schedule, reports: {}, ...(scopes && { scope: scopes }) };
  if (evidence && saveReportsDir)
    saveEvidence(
      saveReportsDir,
      evidence,
      outputs.filter(({ scan }) => scan !== null).map(({ name, pillar }) => name + '.' + pillar),
    );
  return {
    units,
    skipped,
    evidence,
    engines,
    scopes,
    unverifiableHashes,
    timings:
      recorded?.timings.filter(
        (time) => pins[time.repo] && (time.pillar === 'combined' || pillars.includes(time.pillar)),
      ) ?? timings,
    schedule,
    allReposScheduled: eligible.length === repos.length,
    // A legacy report directory can contain a subset of the corpus. Missing units were never attempted.
    failedChecks: units.length < (options.from ? outputs.filter(({ scan }) => scan !== null).length : outputs.length),
  };
}
