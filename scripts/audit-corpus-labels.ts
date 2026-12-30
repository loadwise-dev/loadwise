// Inspect labelled discrepancies in a saved run. Never scan a checkout or write scores.
import path from 'node:path';
import { packageRoot } from '../lib/shared/package-root.js';
import { computeLabelDigest, readLabels, readManifest } from './score-corpus.js';
import { parseArgs } from './score-corpus-args.js';
import { collectUnits } from './score-corpus-collect.js';
import { producer } from './score-corpus-evidence.js';
import { checkerTotals, labelKey, normalizeFile, scoreUnits } from './score-corpus-metrics.js';
import type { Label, ScanUnit } from './score-corpus-metrics.js';
import { PILLARS } from './scorecard.js';

const nearbyRadius = 3;

// A nearby finding can indicate a stale anchor. It cannot satisfy the label, and a line
// already assigned to a different label for this rule is not an alternative anchor.
function missedEvidence(unit: ScanUnit, label: Label, labelled: ReadonlySet<string>) {
  const contextualReasons = new Set<string>();
  const nearbyLines = new Set<number>();
  for (const finding of unit.findings) {
    if (finding.ruleId !== label.ruleId || Math.abs(finding.line - label.line) > nearbyRadius) continue;
    const file = unit.resolveFile ? unit.resolveFile(finding.file) : normalizeFile(finding.file, unit.repo);
    if (file !== label.file) continue;
    if (finding.line === label.line) {
      if (finding.contextualReason) contextualReasons.add(finding.contextualReason);
    } else if (!finding.contextualReason && !labelled.has(labelKey(unit.repo, { ...label, line: finding.line }))) {
      nearbyLines.add(finding.line);
    }
  }
  return {
    contextualReasons: [...contextualReasons].sort((left, right) => left.localeCompare(right, 'en')),
    nearbyLines: [...nearbyLines].sort((a, b) => Math.abs(a - label.line) - Math.abs(b - label.line) || a - b),
  };
}

export function auditLabels(units: readonly ScanUnit[], labels: Record<string, Label[]>) {
  const { rules, labelResults } = scoreUnits(units, labels);
  const ambiguousLabels = labelResults
    .filter(({ ambiguous }) => ambiguous)
    .map(({ key }) => key)
    .sort((left, right) => left.localeCompare(right, 'en'));
  const byUnit = new Map(units.map((unit) => [unit.repo + '.' + unit.pillar, unit]));
  const labelled = new Set(labelResults.map(({ key }) => key));
  const positiveLines = new Map<string, number[]>();
  const group = (repo: string, label: Label) => JSON.stringify([repo, label.pillar, label.ruleId, label.file]);
  for (const { repo, label, present, findingLine } of labelResults) {
    if (findingLine !== undefined) labelled.add(labelKey(repo, { ...label, line: findingLine }));
    if (!present || label.verdict === 'fp') continue;
    const key = group(repo, label);
    const lines = positiveLines.get(key) ?? [];
    lines.push(findingLine ?? label.line);
    positiveLines.set(key, lines);
  }
  for (const lines of positiveLines.values()) lines.sort((a, b) => a - b);
  const discrepancies = [];
  for (const { repo, label, present, ambiguous, findingLine } of labelResults) {
    if (ambiguous) continue;
    const expected = label.verdict !== 'fp';
    if (present === expected) continue;
    const unit = byUnit.get(repo + '.' + label.pillar);
    if (!unit) throw new Error('Missing scored unit for ' + repo + '.' + label.pillar);
    discrepancies.push({
      repo,
      ...label,
      ...(findingLine !== undefined && { findingLine }),
      outcome: present ? 'fp' : 'missed',
      ...(present && { preserveLines: positiveLines.get(group(repo, label)) ?? [] }),
      ...(!present && missedEvidence(unit, label, labelled)),
    });
  }
  discrepancies.sort((a, b) => {
    const keyA = labelKey(a.repo, a);
    const keyB = labelKey(b.repo, b);
    return keyA < keyB ? -1 : keyA > keyB ? 1 : 0;
  });
  return {
    scoredLabels: labelResults.length - ambiguousLabels.length,
    ambiguousLabels,
    checkers: checkerTotals(rules, Object.keys(PILLARS)),
    discrepancies,
  };
}

export async function auditReports(argv: string[]) {
  const options = parseArgs(argv);
  if (!options.from?.trim() || Object.keys(options).some((key) => key !== 'from' && key !== 'holdout'))
    throw new Error('Usage: node dist/scripts/audit-corpus-labels.js [--holdout] --from <saved-reports>');
  const manifest = readManifest(options.holdout);
  const names = manifest.repos.map(({ name }) => name);
  const labels = readLabels(names, options.holdout);
  const source = producer(packageRoot, undefined, manifest, computeLabelDigest(labels, names));
  const { units, skipped, evidence, unverifiableHashes } = await collectUnits({
    options,
    repos: manifest.repos,
    source,
    pillars: Object.keys(PILLARS),
    labelsByRepo: labels,
  });
  if (!units.length) throw new Error('No usable saved reports. ' + (skipped[0] ?? ''));
  const warnings = [];
  for (const repo of unverifiableHashes)
    if (units.some((unit) => unit.repo === repo))
      warnings.push(`No pinned checkout for ${repo}. Shifted labels could not be matched by line content.`);
  if (!evidence) warnings.push('Missing corpus-run.json. The original checkout revisions cannot be verified.');
  else {
    if (source.manifestDigest !== evidence.manifestDigest) warnings.push('The corpus manifest changed.');
    if (source.labelDigest !== evidence.labelDigest) warnings.push('The labels changed since the reports were saved.');
  }
  return {
    scanned: units.length,
    skipped,
    partial: units
      .filter((unit) => unit.unparsedFiles || unit.standaloneOnly)
      .map((unit) => ({
        unit: unit.repo + '.' + unit.pillar,
        unparsedFiles: unit.unparsedFiles?.size ?? 0,
        standaloneOnly: !!unit.standaloneOnly,
      })),
    warnings,
    ...auditLabels(units, labels),
  };
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) {
  try {
    console.log(JSON.stringify(await auditReports(process.argv.slice(2)), null, 2));
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    process.exitCode = 1;
  }
}
