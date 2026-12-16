// Scores loadwise against the hand-labelled corpus in bench/corpus and fails on regressions.
// Usage: node dist/scripts/score-corpus.js [--from <dir>] [--loadwise <dir>] [--corpus <dir>] [--repos
// a,b]
//        [--rules a,b] [--concurrency n] [--heavy-concurrency n] [--min-precision <0..1>] [--write-scores]
//        [--strict] [--save-reports <dir>] [--json] [--sample <n>] [--scorecard] [--holdout]
// --save-reports requires a new directory for each candidate. --write-scores promotes only
// a reviewed --from batch, with all strict checks enabled.
// For a legacy scores.json without provenance, first replay with --from <dir> --strict.
// Independently verify the original checkout pins and checker engines against the candidate.
// Only if they match, use --from <dir> --write-scores --reviewed-legacy-baseline once.
// Include --allow-partial in both commands for reviewed parser exclusions.
// --rules scans only the repositories with labels for those rules (`rule` or `pillar/rule`), with only
// their checkers, and reports only those rules: a quick check while changing a detector.
// Scans run in parallel, up to 4 at once by default; lower --concurrency when memory is short. The
// largest repositories then run one at a time; --heavy-concurrency n runs them n at a time alongside
// the others instead, which is faster but holds more scans in memory at once.
// Each scanned repo and pillar reports its wall time (text table, or `timings` with --json); with
// parallel scans the times include contention, so use --concurrency 1 to compare them.
// --scorecard needs no scan: it reads the label files and bench/corpus/scores.json and writes
// scorecard.md.

import fs from 'node:fs';
import path from 'node:path';
import { writeFileAtomic } from '../lib/shared/system/atomic-write.js';
import { errorCode } from '../lib/shared/system/error-code.js';
import { collectUnits, gitHead } from './score-corpus-collect.js';
import { selectCorpusRepos } from './corpus-selection.js';
import { coverageFailures, digest, evidenceFailures, producer } from './score-corpus-evidence.js';
import { sampleWarnings } from './score-corpus-sample.js';
import {
  HEAVY_REPOS,
  parseCombinedScan,
  parseScan,
  partitionRepos,
  validCorpusName,
  STANDALONE_RELIABILITY_RULE,
} from './score-corpus-runner.js';
import type { CorpusRepo } from './score-corpus-runner.js';
import { packagePath, packageRoot } from '../lib/shared/package-root.js';
import { parseJsonFile } from '../lib/shared/system/read-json.js';
import { PILLARS, registeredRules, fixRuleIds, buildScorecard, formatScorecard } from './scorecard.js';
import type { LabelCounts } from './scorecard.js';
import { parseArgs } from './score-corpus-args.js';
import type { ScoreOptions } from './score-corpus-args.js';
import { completedTimings, findSlowdowns, formatTimings, timingBaseline } from './score-corpus-timings.js';
import { pickRules, selectRuleTargets } from './score-corpus-rules.js';
import type { RuleTargets } from './score-corpus-rules.js';
import {
  PRECISION_FLOOR,
  MINIMUM_LABELS_FOR_FLOOR,
  normalizeFile,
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
  checkerTotals,
  checkerFailures,
  onBaselineCoverage,
} from './score-corpus-metrics.js';
import type { Label, StatsByRule, StoredScores } from './score-corpus-metrics.js';

const CORPUS_DIR = packagePath('bench', 'corpus');
const HOLDOUT_DIR = path.join(CORPUS_DIR, 'holdout');
const SCORES_PATH = path.join(CORPUS_DIR, 'scores.json');
const SCORECARD_PATH = path.join(CORPUS_DIR, 'scorecard.md');
const FLOOR_EXCEPTIONS_PATH = path.join(CORPUS_DIR, 'precision-floor-exceptions.json');
const RULE_COLUMN_WIDTH = 52;
const NUMBER_COLUMN_WIDTH = 6;

function readManifest(holdout = false) {
  const manifest = parseJsonFile<{ repos: (CorpusRepo & { url: string })[] }>(
    path.join(holdout ? HOLDOUT_DIR : CORPUS_DIR, 'manifest.json'),
  );
  const names = manifest.repos.map(({ name }) => name);
  if (!names.length || !names.every(validCorpusName) || new Set(names).size !== names.length)
    throw new Error('Invalid or duplicate corpus repository name.');
  return manifest;
}

function readLabels(repoNames: readonly string[], holdout = false): Record<string, Label[]> {
  const labelsByRepo: Record<string, Label[]> = {};
  for (const repo of repoNames) {
    const file = path.join(holdout ? HOLDOUT_DIR : CORPUS_DIR, 'labels', `${repo}.json`);
    labelsByRepo[repo] = fs.existsSync(file) ? parseJsonFile<Label[]>(file) : [];
  }
  return labelsByRepo;
}

function formatRuleTable(rules: StatsByRule): string {
  const percent = (value: number | null) => (value === null ? '-' : `${(value * 100).toFixed(0)}%`);
  const columns = ['TP', 'FP', 'miss', 'unlab', 'ctx', 'prec', 'rec'];
  const line = (name: string, cells: readonly (string | number)[]) =>
    name.padEnd(RULE_COLUMN_WIDTH) + cells.map((cell) => String(cell).padStart(NUMBER_COLUMN_WIDTH)).join('');
  const rows = Object.keys(rules)
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
    .map((key) => {
      const stats = rules[key];
      const { tp, fp, missed, unlabelled, contextual, precision, recall } = stats;
      return line(key, [tp, fp, missed, unlabelled, contextual, percent(precision), percent(recall)]);
    });
  return [line('rule', columns), ...rows].join('\n');
}

function countLabels(labels: readonly Label[]): Record<string, LabelCounts> {
  const counts: Record<string, LabelCounts> = {};
  for (const { pillar, ruleId, verdict } of labels) {
    const entry = (counts[ruleKey(pillar, ruleId)] ??= { tp: 0, fp: 0, missed: 0 });
    if (verdict === 'tp' || verdict === 'fp' || verdict === 'missed') entry[verdict]++;
  }
  return counts;
}

function computeLabelDigest(labelsByRepo: Record<string, Label[]>, repoNames: readonly string[]): string {
  const entries = repoNames
    .flatMap((repo) => (labelsByRepo[repo] ?? []).map((entry) => `${labelKey(repo, entry)}:${entry.verdict}`))
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  return digest(entries.join('\n'));
}

function findStaleLabelKeys(
  diskKeys: Iterable<string>,
  storedLabels: Readonly<Record<string, boolean>>,
): { missing: string[]; extra: string[] } {
  const onDisk = new Set(diskKeys);
  const inScores = new Set(Object.keys(storedLabels));
  const missing = [...onDisk].filter((key) => !inScores.has(key)).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  const extra = [...inScores].filter((key) => !onDisk.has(key)).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  return { missing, extra };
}

async function writeScorecard(): Promise<number> {
  const registry = registeredRules();
  const entries = await Promise.all(
    Object.keys(PILLARS).map(async (pillar) => [pillar, await fixRuleIds(pillar)] as const),
  );
  const fixIdsByPillar = Object.fromEntries(entries);
  const stored = parseJsonFile<StoredScores>(SCORES_PATH);
  const manifest = readManifest();
  const repoNames = manifest.repos.map((repo) => repo.name);
  if (!stored.labels) {
    console.error(
      'Cannot write scorecard: scores.json has no label snapshot. Restore the reviewed label baseline first.',
    );
    return 1;
  }
  const labelsByRepo = readLabels(repoNames);
  // A unit left out of a partial run (--allow-partial) has no label states to compare.
  const scannedUnits = stored.scanned ? new Set(stored.scanned) : undefined;
  const standaloneUnits = new Set(stored.partialStandalone);
  const coveredLabels = repoNames.flatMap((repo) =>
    (labelsByRepo[repo] ?? [])
      .filter((entry) => {
        const unit = `${repo}.${entry.pillar}`;
        const skippedFiles = stored.partial?.[unit];
        return (
          (!scannedUnits || scannedUnits.has(unit)) &&
          !skippedFiles?.includes(entry.file) &&
          coversRule(entry.pillar, entry.ruleId, Boolean(skippedFiles), standaloneUnits.has(unit))
        );
      })
      .map((label) => ({ repo, label })),
  );
  const diskKeys = coveredLabels.map(({ repo, label }) => labelKey(repo, label));
  const { missing, extra } = findStaleLabelKeys(diskKeys, stored.labels);
  if (missing.length > 0 || extra.length > 0) {
    console.error(
      `Cannot write scorecard: scores.json labels are stale (${missing.length} missing, ${extra.length} extra vs bench/corpus/labels). Reconcile the reviewed label baseline first.`,
    );
    return 1;
  }
  if (stored.labelDigest && stored.labelDigest !== computeLabelDigest(labelsByRepo, repoNames)) {
    console.error(
      'Cannot write scorecard: scores.json label verdicts are stale vs bench/corpus/labels. Review the label changes separately.',
    );
    return 1;
  }
  const scanned = stored.scanned ?? [];
  const scorecard = buildScorecard(
    registry,
    countLabels(coveredLabels.map(({ label }) => label)),
    stored.rules,
    fixIdsByPillar,
    scanned,
  );
  const markdown = formatScorecard(scorecard, {
    repoNames,
    scanned,
    partial: stored.partial,
    partialStandalone: stored.partialStandalone,
  });
  // Leave the current scorecard intact when formatting fails.
  const prettier = await import('prettier');
  const options = await prettier.resolveConfig(SCORECARD_PATH, { editorconfig: true });
  const formatted = await prettier.format(markdown, { ...options, filepath: SCORECARD_PATH });
  writeFileAtomic(SCORECARD_PATH, formatted);
  console.log(`Wrote ${path.relative(process.cwd(), SCORECARD_PATH)}`);
  return 0;
}

function readFloorExceptions(): { rule: string }[] {
  return fs.existsSync(FLOOR_EXCEPTIONS_PATH) ? parseJsonFile<{ rule: string }[]>(FLOOR_EXCEPTIONS_PATH) : [];
}

function readBaseline(file: string): StoredScores {
  if (!fs.existsSync(file)) return { scanned: [], rules: {} };
  return parseJsonFile<StoredScores>(file);
}

async function main(argv: readonly string[], scoresPath = SCORES_PATH): Promise<number> {
  let options: ScoreOptions;
  let minPrecision: number | undefined;
  let heavyConcurrency: number | undefined;
  try {
    options = parseArgs(argv);
    minPrecision = parseMinPrecision(options['min-precision']);
    if (options['heavy-concurrency'] !== undefined) heavyConcurrency = Number(options['heavy-concurrency']);
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    return 1;
  }
  if (options.scorecard) return await writeScorecard();
  const manifest = readManifest(options.holdout);
  let selectedRepos: CorpusRepo[];
  try {
    selectedRepos = selectCorpusRepos(manifest.repos, options.repos);
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    return 1;
  }
  const repoNames = manifest.repos.map(({ name }) => name);
  const allLabels = readLabels(repoNames, options.holdout);
  const labelsByRepo = Object.fromEntries(selectedRepos.map(({ name }) => [name, allLabels[name]]));
  const labelDigest = computeLabelDigest(allLabels, repoNames);
  const strict = Boolean(options.strict || options['write-scores']);
  const root = path.resolve(options.loadwise ?? packageRoot);
  const source = producer(
    root,
    strict || options['save-reports'] ? gitHead(root) : undefined,
    manifest,
    labelDigest,
    packageRoot,
  );
  let targets: RuleTargets | undefined;
  try {
    if (options.rules !== undefined && options['write-scores']) throw new Error('--rules cannot write scores.');
    if (options.rules !== undefined) targets = selectRuleTargets(options.rules, labelsByRepo);
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    return 1;
  }
  const repos = selectedRepos.filter((repo) => !targets || targets.repos.has(repo.name));
  const pillars = targets ? [...targets.pillars] : Object.keys(PILLARS);
  const { units, skipped, timings, schedule, allReposScheduled, failedChecks, evidence, engines } = await collectUnits({
    options,
    repos,
    source,
    pillars,
    heavyConcurrency,
  });
  const scored = scoreUnits(units, labelsByRepo);
  // A targeted run reports only the requested rules; the other rules saw a fraction of the corpus.
  const requestedRules = targets?.ruleKeys;
  const current = requestedRules
    ? {
        rules: pickRules(scored.rules, requestedRules),
        labelResults: scored.labelResults.filter(({ label }) =>
          requestedRules.has(ruleKey(label.pillar, label.ruleId)),
        ),
      }
    : scored;
  const scoredRuleKeys = new Set(current.labelResults.map(({ label }) => ruleKey(label.pillar, label.ruleId)));
  const unscoredRules = [...(requestedRules ?? [])].filter((key) => !scoredRuleKeys.has(key));
  const unitsByName = new Map(units.map((unit) => [`${unit.repo}.${unit.pillar}`, unit]));
  const ordinal = (left: string, right: string) => (left < right ? -1 : left > right ? 1 : 0);
  const scanned = [...unitsByName.keys()].sort(ordinal);
  const partial = Object.fromEntries(
    scanned.flatMap((name) => {
      const files = unitsByName.get(name)?.unparsedFiles;
      return files ? [[name, [...files].sort(ordinal)]] : [];
    }),
  );
  const partialStandalone = scanned.filter((name) => unitsByName.get(name)?.standaloneOnly);
  const partialNotes = Object.entries(partial).map(([unit, files]) => {
    const scope = unit.endsWith('.maint')
      ? ' Cross-file rules are unmeasured.'
      : partialStandalone.includes(unit)
        ? ` Only ${STANDALONE_RELIABILITY_RULE} was measured.`
        : '';
    return `partial ${unit}: skipped files ${files.join(', ')}.${scope}`;
  });
  const completeUnits = new Set(scanned.filter((name) => !unitsByName.get(name)?.unparsedFiles));
  const comparableTimings =
    allReposScheduled && options.repos === undefined && !targets
      ? completedTimings(timings, completeUnits, pillars)
      : [];
  const { belowMinPrecision, insufficientPrecisionEvidence } = precisionGate(current.rules, minPrecision);
  const precisionFailed = insufficientPrecisionEvidence || belowMinPrecision.length > 0;

  let baseline: StoredScores;
  try {
    baseline = options.holdout ? { scanned: [], rules: {} } : readBaseline(scoresPath);
  } catch (error) {
    if (!(error instanceof SyntaxError)) throw error;
    console.error('The existing score snapshot is invalid JSON. Restore the reviewed baseline before comparing.');
    return 1;
  }
  const coverage = { scanned, partial, partialStandalone };
  const expectedUnits = manifest.repos.length * Object.keys(PILLARS).length;
  const checkers = checkerTotals(current.rules, pillars);
  const partialCheckerTotals = Boolean(targets) || scanned.length !== expectedUnits;
  const strictFailures = strict
    ? [
        ...coverageFailures(coverage, baseline, expectedUnits, Boolean(options['allow-partial'])),
        ...evidenceFailures({
          expected: source,
          observed: evidence,
          repos: manifest.repos,
          units: scanned,
          engines,
          replay: Boolean(options.from),
        }),
        ...(partialCheckerTotals ? [] : checkerFailures(checkers)),
      ]
    : [];
  const legacyBaseline = baseline.provenance === undefined;
  if (options['write-scores'] && legacyBaseline && !options['reviewed-legacy-baseline'])
    strictFailures.push(
      'Baseline provenance is missing. Verify the original pins and engines before using --reviewed-legacy-baseline.',
    );
  if (options['reviewed-legacy-baseline'] && !legacyBaseline)
    strictFailures.push('--reviewed-legacy-baseline is only valid for scores without provenance.');
  if (strict && !legacyBaseline && baseline.provenance?.manifestDigest !== source.manifestDigest)
    strictFailures.push('The pinned manifest changed. Re-establish comparable evidence before promotion.');
  if (strict && !legacyBaseline && scanned.some((key) => engines[key] !== baseline.provenance?.engines?.[key]))
    strictFailures.push('The checker engines differ from the baseline.');
  const samples = options.sample
    ? sampleWarnings(units, labelsByRepo, Number(options.sample), requestedRules)
    : undefined;
  const sameFileCoverage =
    JSON.stringify(partial) === JSON.stringify(baseline.partial ?? {}) &&
    JSON.stringify(partialStandalone) === JSON.stringify(baseline.partialStandalone ?? []);
  const sameUnits = JSON.stringify(scanned) === JSON.stringify(baseline.scanned);
  if (options['reviewed-legacy-baseline'] && !sameUnits)
    strictFailures.push('Legacy promotion requires the same reviewed checker runs.');
  const compareRecovered =
    strict && sameUnits && !sameFileCoverage && coverageFailures(coverage, baseline, expectedUnits, true).length === 0;
  const comparable = compareRecovered ? scoreUnits(onBaselineCoverage(units, baseline), labelsByRepo) : current;
  const compareMetrics = sameUnits && (sameFileCoverage || compareRecovered);
  const baselineRules = requestedRules ? pickRules(baseline.rules, requestedRules) : baseline.rules;
  const regressions = findRegressions(comparable, { ...baseline, rules: baselineRules }, { compareMetrics });
  if (strict && !baseline.labels) strictFailures.push('A reviewed label baseline is required.');
  if (strict && baseline.labelDigest !== labelDigest)
    strictFailures.push('Missing or changed baseline label digest. Review the label changes separately.');
  if (strict && sameUnits && baseline.labels) {
    const active = new Set(current.labelResults.map(({ key }) => key));
    for (const key of Object.keys(baseline.labels))
      if (!active.has(key)) strictFailures.push('Lost reviewed site: ' + key);
  }
  const matchedCheckers = compareRecovered ? checkerTotals(comparable.rules, pillars) : undefined;
  const deltas = targets || !compareMetrics ? [] : countDeltas(comparable, baseline);
  // Only a full run has every repository's timing to compare; slowdowns warn without failing the run.
  const timingNote =
    comparableTimings.length && baseline.timings && baseline.timings.schedule !== schedule
      ? `Timing comparison skipped because the baseline used ${baseline.timings.schedule} and this run used ${schedule}.`
      : undefined;
  const slowdowns = findSlowdowns(comparableTimings, baseline.timings, schedule);
  const belowFloor = findBelowFloor(current.rules, options.holdout ? [] : readFloorExceptions());
  const incompleteRun = !options['allow-partial'] && failedChecks;
  const exitCode =
    regressions.length > 0 ||
    belowFloor.length > 0 ||
    precisionFailed ||
    unscoredRules.length > 0 ||
    incompleteRun ||
    strictFailures.length > 0
      ? 1
      : 0;
  if (options['write-scores']) {
    for (const note of skipped) console.error(`skipped ${note}`);
    for (const note of partialNotes) console.error(note);
    if (!scanned.length) console.error('Cannot write scores: no corpus units were scanned.');
    else if (scanned.length !== expectedUnits)
      console.error(
        `Cannot write scores: partial scan (${scanned.length}/${expectedUnits} units scanned, ${skipped.length} skipped).`,
      );
    else if (exitCode || !evidence) console.error('Cannot write scores: candidate failed strict checks.');
    else {
      const storedTimings = timingBaseline(comparableTimings, schedule, baseline.timings);
      const snapshot: StoredScores = {
        scanned,
        ...(partialNotes.length ? { partial } : {}),
        ...(partialStandalone.length ? { partialStandalone } : {}),
        rules: current.rules,
        labels: labelStates(current.labelResults),
        labelDigest,
        provenance: evidence,
        ...(storedTimings ? { timings: storedTimings } : {}),
      };
      const lock = scoresPath + '.lock';
      let descriptor: number;
      try {
        descriptor = fs.openSync(lock, 'wx');
      } catch (error) {
        if (errorCode(error) !== 'EEXIST') throw error;
        throw new Error(
          `Score promotion lock exists at ${lock}. Check its PID and remove the lock only after confirming the writer stopped.`,
        );
      }
      try {
        fs.writeFileSync(descriptor, `${process.pid}\n`);
        if (JSON.stringify(readBaseline(scoresPath)) !== JSON.stringify(baseline))
          throw new Error('The reviewed scores changed during promotion. Compare with the new baseline first.');
        if (
          digest(JSON.stringify(readManifest())) !== source.manifestDigest ||
          computeLabelDigest(readLabels(repoNames), repoNames) !== labelDigest
        )
          throw new Error('Corpus inputs changed during promotion. Review a new candidate first.');
        writeFileAtomic(scoresPath, JSON.stringify(snapshot, null, 2) + '\n');
      } finally {
        fs.closeSync(descriptor);
        fs.unlinkSync(lock);
      }
      console.error('Wrote ' + path.relative(process.cwd(), scoresPath));
    }
  }

  if (options.json) {
    console.log(
      JSON.stringify(
        {
          ...(options.holdout && { holdout: true }),
          ...coverage,
          checkers,
          partialCheckerTotals,
          matchedCheckers,
          samples,
          strictFailures,
          provenance: evidence,
          skipped,
          timings,
          slowdowns,
          timingNote,
          unscoredRules,
          rules: current.rules,
          deltas,
          regressions,
          belowFloor,
          belowMinPrecision,
          insufficientPrecisionEvidence,
        },
        null,
        2,
      ),
    );
    return exitCode;
  }
  console.log(formatRuleTable(current.rules));
  if (partialCheckerTotals) console.log('Checker totals cover only the selected rules and scanned units.');
  console.log(formatRuleTable(checkers));
  if (matchedCheckers) console.log('On previous coverage\n' + formatRuleTable(matchedCheckers));
  for (const failure of strictFailures) console.error('STRICT ' + failure);
  if (timings.length > 0) console.log(formatTimings(timings));
  if (timingNote) console.log(timingNote);
  for (const warning of slowdowns) console.log(`SLOWER ${warning}`);
  for (const note of skipped) console.log(`skipped ${note}`);
  for (const note of partialNotes) console.log(note);
  if (options.holdout) console.log('Independent holdout measurement. No baseline comparison.');
  else if (!compareMetrics) console.log('Scan coverage differs from the baseline. Label checks apply where available.');
  for (const { rule, before, after } of deltas) console.log(`count delta ${rule}: ${before} -> ${after}`);
  for (const regression of regressions) console.log(`REGRESSION ${regression}`);
  if (unscoredRules.length) console.log(`No scanned corpus labels for ${unscoredRules.join(', ')}.`);
  if (belowFloor.length > 0) console.log(`Below precision floor (${PRECISION_FLOOR}):`);
  for (const key of belowFloor) console.log(`  ${key} precision ${current.rules[key].precision}`);
  if (belowMinPrecision.length > 0) console.log(`Below --min-precision (${minPrecision}):`);
  for (const key of belowMinPrecision) {
    const value = key === 'overall' ? overallPrecision(current.rules) : current.rules[key].precision;
    console.log(`  ${key} precision ${value}`);
  }
  return exitCode;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename)
  main(process.argv.slice(2))
    .then((code) => {
      process.exitCode = code;
    })
    .catch((error: unknown) => {
      const text = error instanceof Error ? error.message : String(error);
      console.error(text.replaceAll(/[\r\n]+/g, ' '));
      process.exitCode = 1;
    });

export {
  readManifest,
  readLabels,
  computeLabelDigest,
  normalizeFile,
  scoreUnits,
  findRegressions,
  countDeltas,
  labelStates,
  labelKey,
  findStaleLabelKeys,
  findBelowFloor,
  parseArgs,
  parseMinPrecision,
  parseScan,
  parseCombinedScan,
  partitionRepos,
  HEAVY_REPOS,
  overallPrecision,
  findBelowMinPrecision,
  formatTimings,
  main,
  PRECISION_FLOOR,
  MINIMUM_LABELS_FOR_FLOOR,
};
