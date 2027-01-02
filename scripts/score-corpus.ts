// Scores loadwise against the hand-labelled corpus in bench/corpus and fails on regressions.
// Usage: node dist/scripts/score-corpus.js [--from <dir>] [--loadwise <dir>] [--corpus <dir>] [--repos
// a,b]
//        [--rules a,b] [--concurrency n] [--heavy-concurrency n] [--min-precision <0..1>] [--write-scores]
//        [--strict] [--save-reports <dir>] [--json] [--sample <n>] [--scorecard] [--holdout]
//        [--labelled-scope] [--compare-scope <fullReportsDir>] [--holdout-purpose <text>]
// --save-reports requires a new directory for each candidate. --write-scores promotes only
// a reviewed --from batch, with all strict checks enabled.
// For a legacy scores.json without provenance, first replay with --from <dir> --strict.
// Independently verify the original checkout pins and checker engines against the candidate.
// Only if they match, use --from <dir> --write-scores --reviewed-legacy-baseline once.
// Include --allow-partial in both commands for reviewed parser exclusions.
// After a manifest or label change, --reviewed-corpus-change re-establishes the baseline with the baseline's own
// build; see "Changing the corpus" in bench/corpus/README.md.
// --rules scans only the repositories with labels for those rules (`rule` or `pillar/rule`), with only
// their checkers, and reports only those rules: a quick check while changing a detector.
// Scans run in parallel, up to 4 at once by default; lower --concurrency when memory is short. The
// largest repositories then run one at a time; --heavy-concurrency n runs them n at a time alongside
// the others instead, which is faster but holds more scans in memory at once.
// Each scanned repo and pillar reports its wall time (text table, or `timings` with --json); with
// parallel scans the times include contention, so use --concurrency 1 to compare them.
// --labelled-scope scans workspace packages that hold labelled files. It scans a repo fully if listed in
// bench/corpus/scope-exclusions.json, if no workspace contains labels, or if the number or share of labels
// outside workspaces exceeds the limits in selectLabelledScope. Otherwise those labels are listed as
// uncovered and excluded from scoring. Reports record the scope. A scoped run cannot be promoted.
// Its timings and counts are not comparable with full scans. To compare label outcomes, use
// `--from <scopedReports> --compare-scope <fullReports>`. This replays both directories and lists
// every label whose present/absent outcome differs, exiting 1 if any do.
// --holdout requires --holdout-purpose and appends the run to bench/corpus/holdout/consultations.json, the
// holdout's consultation budget log. The JSON report carries repo-clustered 95% intervals (`intervals`) and the
// per-repo counts behind them (`ruleClusters`).
// --scorecard needs no scan: it reads the label files and bench/corpus/scores.json and writes
// scorecard.md.

import fs from 'node:fs';
import path from 'node:path';
import { writeFileAtomic } from '../lib/shared/system/atomic-write.js';
import { errorCode } from '../lib/shared/system/error-code.js';
import { compareText } from '../lib/shared/system/compare-text.js';
import { collectUnits, gitHead } from './score-corpus-collect.js';
import { selectCorpusRepos } from './corpus-selection.js';
import { coverageFailures, digest, evidenceFailures, producer, readEvidence } from './score-corpus-evidence.js';
import { sampleWarnings } from './score-corpus-sample.js';
import {
  HEAVY_REPOS,
  parseCombinedScan,
  parseScan,
  partitionRepos,
  STANDALONE_RELIABILITY_RULE,
} from './score-corpus-runner.js';
import type { CorpusRepo } from './score-corpus-runner.js';
import { packageRoot } from '../lib/shared/package-root.js';
import { PILLARS } from './scorecard.js';
import { parseArgs } from './score-corpus-args.js';
import type { ScoreOptions } from './score-corpus-args.js';
import { completedTimings, findSlowdowns, formatTimings, timingBaseline } from './score-corpus-timings.js';
import { pickRules, selectRuleTargets } from './score-corpus-rules.js';
import type { RuleTargets } from './score-corpus-rules.js';
import {
  excludeUncoveredLabels,
  isScopedRun,
  readScopeExclusions,
  SCOPED_REFUSAL,
  scopedRepos,
} from './score-corpus-scope.js';
import {
  PRECISION_FLOOR,
  MINIMUM_LABELS_FOR_FLOOR,
  normalizeFile,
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
  precisionForGate,
  precisionGate,
  checkerTotals,
  checkerFailures,
  onBaselineCoverage,
} from './score-corpus-metrics.js';
import type { ScoreResult, StatsByRule, StoredScores } from './score-corpus-metrics.js';
import { formatInterval, intervalsFor, pillarClusters, ruleClusters } from './score-corpus-intervals.js';
import { appendConsultation, budgetWarning, todayUtc } from './holdout-consultations.js';
import {
  computeLabelDigest,
  CONSULTATIONS_PATH,
  findStaleLabelKeys,
  readBaseline,
  readFloorExceptions,
  readLabels,
  readManifest,
  SCOPE_EXCLUSIONS_PATH,
  SCORES_PATH,
  withNewUnitCoverage,
} from './score-corpus-inputs.js';
import { writeScorecard } from './score-corpus-scorecard.js';
import { compareScopedReports } from './score-corpus-compare-scope.js';

const RULE_COLUMN_WIDTH = 52;
const NUMBER_COLUMN_WIDTH = 6;
const CORPUS_CHANGE_GUIDE =
  'Follow "Changing the corpus" in bench/corpus/README.md: re-establish the baseline with its own build first.';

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

/** Logs a holdout run before it produces scores, so an interrupted run still counts against the budget. */
function recordHoldoutConsultation(
  purpose: string,
  root: string,
  manifestDigest: string,
  logPath = CONSULTATIONS_PATH,
  replayDirectory?: string,
): void {
  const scorer = gitHead(root) ?? 'unknown';
  // A replay's scores come from the build that saved them, which older batches without corpus-run.json cannot name.
  const build = replayDirectory ? (readEvidence(replayDirectory)?.commit ?? 'unknown') : scorer;
  const usage = appendConsultation(logPath, {
    date: todayUtc(),
    purpose,
    build,
    ...(replayDirectory && { scorer }),
    manifestDigest,
  });
  const warning = budgetWarning(usage);
  if (warning) console.error(warning);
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
  const holdoutPurpose = options['holdout-purpose']?.trim();
  if (options.holdout && !holdoutPurpose) {
    console.error('--holdout requires --holdout-purpose <text>: every consultation is logged against its budget.');
    return 1;
  }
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
  if (options.holdout && holdoutPurpose)
    recordHoldoutConsultation(
      holdoutPurpose,
      root,
      source.manifestDigest,
      undefined,
      options.from && path.resolve(options.from),
    );
  const repos = selectedRepos.filter((repo) => !targets || targets.repos.has(repo.name));
  if (options['compare-scope']) return await compareScopedReports(options, repos, labelsByRepo, source, targets);
  const pillars = targets ? [...targets.pillars] : Object.keys(PILLARS);
  const {
    units,
    skipped,
    timings,
    schedule,
    allReposScheduled,
    failedChecks,
    evidence,
    engines,
    scopes,
    unverifiableHashes,
  } = await collectUnits({
    options,
    repos,
    source,
    pillars,
    heavyConcurrency,
    labelsByRepo,
    scopeExclusions: options['labelled-scope'] ? readScopeExclusions(SCOPE_EXCLUSIONS_PATH) : undefined,
  });
  const scoped = isScopedRun(scopes);
  const { scoredLabels, uncoveredLabels } = excludeUncoveredLabels(labelsByRepo, scopes, labelKey);
  if (scoped && strict) {
    console.error(SCOPED_REFUSAL);
    return 1;
  }
  const scored = scoreUnits(units, scoredLabels);
  // A targeted run reports only the requested rules; the other rules saw a fraction of the corpus.
  const requestedRules = targets?.ruleKeys;
  const selectRules = (result: ScoreResult): ScoreResult =>
    requestedRules
      ? {
          rules: pickRules(result.rules, requestedRules),
          labelResults: result.labelResults.filter(({ label }) =>
            requestedRules.has(ruleKey(label.pillar, label.ruleId)),
          ),
        }
      : result;
  const current = selectRules(scored);
  // The rule gate's admission evidence: findings hidden only by the default visibility policy are scored as if
  // shown, so a hidden rule can earn default output. Findings an analyzer itself marked contextual stay out.
  const candidateClusters = ruleClusters(
    selectRules(scoreUnits(units, scoredLabels, { includePolicyHidden: true })).labelResults,
  );
  const ambiguousLabels = current.labelResults.filter(({ ambiguous }) => ambiguous).map(({ key }) => key);
  const scoredRuleKeys = new Set(
    current.labelResults.filter(({ ambiguous }) => !ambiguous).map(({ label }) => ruleKey(label.pillar, label.ruleId)),
  );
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
    allReposScheduled && options.repos === undefined && !targets && !scoped
      ? completedTimings(timings, completeUnits, pillars)
      : [];
  // A run with no report or no checkout would otherwise pass with nothing measured.
  const nothingScored = scanned.length === 0;
  if (nothingScored) console.error('Nothing was scored: no checker run produced a report to score.');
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
  const clustersByRule = ruleClusters(current.labelResults);
  const intervals = {
    rules: intervalsFor(clustersByRule),
    checkers: intervalsFor(pillarClusters(clustersByRule, pillars)),
  };
  const partialCheckerTotals = Boolean(targets) || scanned.length !== expectedUnits;
  const corpusChange = Boolean(options['reviewed-corpus-change']);
  const strictFailures = strict
    ? [
        ...coverageFailures(
          coverage,
          corpusChange ? withNewUnitCoverage(baseline, coverage) : baseline,
          expectedUnits,
          Boolean(options['allow-partial']),
        ),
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
  if (corpusChange && (legacyBaseline || source.commit !== baseline.provenance?.commit))
    strictFailures.push(
      `--reviewed-corpus-change re-establishes the baseline with the build that produced it. Scan with --loadwise <checkout of ${baseline.provenance?.commit ?? 'the baseline commit'}>. ${CORPUS_CHANGE_GUIDE}`,
    );
  if (strict && !corpusChange && !legacyBaseline && baseline.provenance?.manifestDigest !== source.manifestDigest)
    strictFailures.push(`The pinned manifest changed. ${CORPUS_CHANGE_GUIDE}`);
  // A repository new to the corpus has no baseline engine to match.
  const baselineUnits = new Set(baseline.scanned);
  if (
    strict &&
    !legacyBaseline &&
    scanned.some(
      (key) => (!corpusChange || baselineUnits.has(key)) && engines[key] !== baseline.provenance?.engines?.[key],
    )
  )
    strictFailures.push('The checker engines differ from the baseline.');
  const samples = options.sample
    ? sampleWarnings(units, scoredLabels, Number(options.sample), requestedRules, scored.labelResults)
    : undefined;
  const sameFileCoverage =
    JSON.stringify(partial) === JSON.stringify(baseline.partial ?? {}) &&
    JSON.stringify(partialStandalone) === JSON.stringify(baseline.partialStandalone ?? []);
  const sameUnits = JSON.stringify(scanned) === JSON.stringify(baseline.scanned);
  if (options['reviewed-legacy-baseline'] && !sameUnits)
    strictFailures.push('Legacy promotion requires the same reviewed checker runs.');
  const compareRecovered =
    strict && sameUnits && !sameFileCoverage && coverageFailures(coverage, baseline, expectedUnits, true).length === 0;
  const comparable = compareRecovered ? scoreUnits(onBaselineCoverage(units, baseline), scoredLabels) : current;
  const compareMetrics = sameUnits && (sameFileCoverage || compareRecovered);
  const baselineRules = requestedRules ? pickRules(baseline.rules, requestedRules) : baseline.rules;
  // A reviewed corpus change is scanned with the baseline's own build, so a precision or recall difference can only
  // come from re-verdicted or added labels. The baseline stores no old verdicts to attribute it per site, so the
  // metric comparison is skipped; label-presence regressions still apply.
  const regressions = findRegressions(
    comparable,
    { ...baseline, rules: baselineRules },
    { compareMetrics: compareMetrics && !corpusChange },
  );
  if (strict && !baseline.labels) strictFailures.push('A reviewed label baseline is required.');
  if (strict && ambiguousLabels.length)
    strictFailures.push(`Cannot verify ${ambiguousLabels.length} ambiguous labels. Resolve competing verdicts first.`);
  if (strict)
    for (const repo of unverifiableHashes)
      strictFailures.push(`No checkout of ${repo} at its pin, so its line-hash label matches cannot be verified.`);
  if (strict && !corpusChange && baseline.labelDigest !== labelDigest)
    strictFailures.push(`Missing or changed baseline label digest. ${CORPUS_CHANGE_GUIDE}`);
  // Removed labels are part of a reviewed corpus change.
  if (strict && !corpusChange && sameUnits && baseline.labels) {
    const active = new Set(current.labelResults.map(({ key }) => key));
    for (const key of Object.keys(baseline.labels))
      if (!active.has(key)) strictFailures.push('Lost reviewed site: ' + key);
  }
  const matchedCheckers = compareRecovered ? checkerTotals(comparable.rules, pillars) : undefined;
  const deltas = targets || scoped || !compareMetrics ? [] : countDeltas(comparable, baseline);
  // Only a full run has every repository's timing to compare; slowdowns warn without failing the run.
  const scopedNote = scoped
    ? `Scoped to labelled workspaces (${[...scopedRepos(scopes)].sort(compareText).join(', ') || 'none'}). Timings, finding counts and unlabelled counts are not comparable with full scans.${uncoveredLabels.length ? ` ${uncoveredLabels.length} labels outside every workspace were excluded from scoring.` : ''}`
    : undefined;
  const timingNote =
    comparableTimings.length && baseline.timings && baseline.timings.schedule !== schedule
      ? `Timing comparison skipped because the baseline used ${baseline.timings.schedule} and this run used ${schedule}.`
      : undefined;
  const slowdowns = findSlowdowns(comparableTimings, baseline.timings, schedule);
  const belowFloor = findBelowFloor(current.rules, options.holdout ? [] : readFloorExceptions());
  const incompleteRun = !options['allow-partial'] && failedChecks;
  const exitCode =
    nothingScored ||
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

  const hashMatchedLabels = current.labelResults.filter(({ viaHash }) => viaHash).length;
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
          ...(scoped && { scoped, scope: scopes, scopedNote, uncoveredLabels }),
          unscoredRules,
          rules: current.rules,
          intervals,
          ruleClusters: clustersByRule,
          candidateRuleClusters: candidateClusters,
          hashMatchedLabels,
          ambiguousLabels,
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
  if (hashMatchedLabels) console.log(`${hashMatchedLabels} labels matched by line-content hash after a line shift.`);
  for (const key of ambiguousLabels)
    console.log(`AMBIGUOUS ${key}: competing labels of opposite verdicts; not scored.`);
  if (partialCheckerTotals) console.log('Checker totals cover only the selected rules and scanned units.');
  console.log(formatRuleTable(checkers));
  for (const [pillar, { precision, recall }] of Object.entries(intervals.checkers))
    console.log(
      `${pillar} 95% repo-clustered: precision ${formatInterval(precision)}; recall ${formatInterval(recall)}`,
    );
  if (matchedCheckers) console.log('On previous coverage\n' + formatRuleTable(matchedCheckers));
  for (const failure of strictFailures) console.error('STRICT ' + failure);
  if (timings.length > 0) console.log(formatTimings(timings));
  if (timingNote) console.log(timingNote);
  if (scopedNote) console.log(scopedNote);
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
    const value = precisionForGate(current.rules, key);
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
  recordHoldoutConsultation,
};
