import path from 'node:path';
import { collectUnits } from './score-corpus-collect.js';
import type { producer } from './score-corpus-evidence.js';
import type { CorpusRepo } from './score-corpus-runner.js';
import type { ScoreOptions } from './score-corpus-args.js';
import type { RuleTargets } from './score-corpus-rules.js';
import { PILLARS } from './scorecard.js';
import { compareLabelOutcomes, excludeUncoveredLabels, scopeComparisonProblems } from './score-corpus-scope.js';
import type { ScopeDifference } from './score-corpus-scope.js';
import { labelKey, ruleKey, scoreUnits } from './score-corpus-metrics.js';
import type { Label, LabelResult } from './score-corpus-metrics.js';

export async function compareScopedReports(
  options: ScoreOptions,
  repos: readonly CorpusRepo[],
  labelsByRepo: Record<string, Label[]>,
  source: ReturnType<typeof producer>,
  targets: RuleTargets | undefined,
): Promise<number> {
  const pillars = targets ? [...targets.pillars] : Object.keys(PILLARS);
  const replay = async (directory: string) => {
    const collected = await collectUnits({
      options: { ...options, from: path.resolve(directory), 'compare-scope': undefined },
      repos,
      source,
      pillars,
      labelsByRepo,
    });
    return { collected, skipped: collected.skipped };
  };
  const scoped = await replay(options.from ?? '');
  const full = await replay(options['compare-scope'] ?? '');
  const problems = scopeComparisonProblems(scoped.collected, full.collected);
  // Labels outside the scoped workspaces are unscored in the scoped run, so neither side counts them.
  const { scoredLabels, uncoveredLabels } = excludeUncoveredLabels(labelsByRepo, scoped.collected.scopes, labelKey);
  const requested = ({ label }: LabelResult) => !targets || targets.ruleKeys.has(ruleKey(label.pillar, label.ruleId));
  const differences = compareLabelOutcomes(
    scoreUnits(scoped.collected.units, scoredLabels).labelResults.filter(requested),
    scoreUnits(full.collected.units, scoredLabels).labelResults.filter(requested),
  );
  const byRepo = new Map<string, ScopeDifference[]>(repos.map(({ name }) => [name, []]));
  for (const difference of differences) byRepo.get(difference.repo)?.push(difference);
  const exitCode = differences.length || problems.length ? 1 : 0;
  if (options.json) {
    console.log(
      JSON.stringify(
        { problems, differences, uncoveredLabels, skipped: { scoped: scoped.skipped, full: full.skipped } },
        null,
        2,
      ),
    );
    return exitCode;
  }
  for (const problem of problems) console.error(`INCOMPARABLE ${problem}`);
  for (const [repo, repoDifferences] of byRepo) {
    console.log(`${repo}: ${repoDifferences.length ? `${repoDifferences.length} differing labels` : 'same outcomes'}`);
    for (const { label, scoped: scopedOutcome, full: fullOutcome } of repoDifferences)
      console.log(`  ${label}: scoped ${scopedOutcome}, full ${fullOutcome}`);
  }
  if (uncoveredLabels.length)
    console.log(`${uncoveredLabels.length} labels outside the scoped workspaces were not compared.`);
  for (const note of scoped.skipped) console.error(`skipped (scoped) ${note}`);
  for (const note of full.skipped) console.error(`skipped (full) ${note}`);
  return exitCode;
}
