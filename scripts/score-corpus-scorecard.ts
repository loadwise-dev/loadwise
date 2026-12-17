import path from 'node:path';
import { writeFileAtomic } from '../lib/shared/system/atomic-write.js';
import { parseJsonFile } from '../lib/shared/system/read-json.js';
import { PILLARS, registeredRules, fixRuleIds, buildScorecard, formatScorecard } from './scorecard.js';
import type { LabelCounts } from './scorecard.js';
import { coversRule, labelIdentities, labelKey, ruleKey } from './score-corpus-metrics.js';
import type { Label, StoredScores } from './score-corpus-metrics.js';
import {
  computeLabelDigest,
  findStaleLabelKeys,
  readLabels,
  readManifest,
  SCORECARD_PATH,
  SCORES_PATH,
} from './score-corpus-inputs.js';

function countLabels(labels: readonly Label[]): Record<string, LabelCounts> {
  const counts: Record<string, LabelCounts> = {};
  for (const { pillar, ruleId, verdict } of labels) {
    const entry = (counts[ruleKey(pillar, ruleId)] ??= { tp: 0, fp: 0, missed: 0 });
    if (verdict === 'tp' || verdict === 'fp' || verdict === 'missed') entry[verdict]++;
  }
  return counts;
}

export async function writeScorecard(): Promise<number> {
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
  const coveredLabels = repoNames.flatMap((repo) => {
    const identities = labelIdentities(repo, labelsByRepo[repo] ?? []);
    return (labelsByRepo[repo] ?? [])
      .filter((entry) => {
        const unit = `${repo}.${entry.pillar}`;
        const skippedFiles = stored.partial?.[unit];
        return (
          (!scannedUnits || scannedUnits.has(unit)) &&
          !skippedFiles?.includes(entry.file) &&
          coversRule(entry.pillar, entry.ruleId, Boolean(skippedFiles), standaloneUnits.has(unit))
        );
      })
      .map((label) => ({ label, key: identities.get(label) ?? labelKey(repo, label) }));
  });
  const diskKeys = coveredLabels.map(({ key }) => key);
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
