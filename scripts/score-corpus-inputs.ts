import fs from 'node:fs';
import path from 'node:path';
import { packagePath } from '../lib/shared/package-root.js';
import { isRecord } from '../lib/shared/system/is-record.js';
import { parseJsonFile } from '../lib/shared/system/read-json.js';
import { digest } from './score-corpus-evidence.js';
import { validCorpusName } from './score-corpus-runner.js';
import type { CorpusRepo } from './score-corpus-runner.js';
import { labelIdentities } from './score-corpus-metrics.js';
import type { Label, StoredScores } from './score-corpus-metrics.js';

export const CORPUS_DIR = packagePath('bench', 'corpus');
export const HOLDOUT_DIR = path.join(CORPUS_DIR, 'holdout');
export const SCORES_PATH = path.join(CORPUS_DIR, 'scores.json');
export const SCORECARD_PATH = path.join(CORPUS_DIR, 'scorecard.md');
export const SCOPE_EXCLUSIONS_PATH = path.join(CORPUS_DIR, 'scope-exclusions.json');
export const FLOOR_EXCEPTIONS_PATH = path.join(CORPUS_DIR, 'precision-floor-exceptions.json');
export const CONSULTATIONS_PATH = path.join(HOLDOUT_DIR, 'consultations.json');

export function readManifest(holdout = false) {
  const manifest = parseJsonFile<{ repos: (CorpusRepo & { url: string })[] }>(
    path.join(holdout ? HOLDOUT_DIR : CORPUS_DIR, 'manifest.json'),
  );
  const names = manifest.repos.map(({ name }) => name);
  if (!names.length || !names.every(validCorpusName) || new Set(names).size !== names.length)
    throw new Error('Invalid or duplicate corpus repository name.');
  return manifest;
}

// A mistyped verdict would otherwise count as a positive when scoring and disappear from admission.
export function readReviewedLabels(file: string): Label[] {
  const entries = parseJsonFile(file);
  if (!Array.isArray(entries)) throw new Error(`${file}: expected an array of labels`);
  const invalid = entries.findIndex(
    (entry) =>
      !isRecord(entry) ||
      typeof entry.pillar !== 'string' ||
      !entry.pillar ||
      typeof entry.ruleId !== 'string' ||
      !entry.ruleId ||
      typeof entry.file !== 'string' ||
      !entry.file ||
      typeof entry.line !== 'number' ||
      !Number.isSafeInteger(entry.line) ||
      entry.line < 1 ||
      (entry.verdict !== 'tp' && entry.verdict !== 'fp' && entry.verdict !== 'missed'),
  );
  if (invalid !== -1) throw new Error(`${file}: invalid label ${invalid + 1}`);
  return entries;
}

export function readLabels(repoNames: readonly string[], holdout = false): Record<string, Label[]> {
  const labelsByRepo: Record<string, Label[]> = {};
  for (const repo of repoNames) {
    const file = path.join(holdout ? HOLDOUT_DIR : CORPUS_DIR, 'labels', `${repo}.json`);
    labelsByRepo[repo] = fs.existsSync(file) ? readReviewedLabels(file) : [];
  }
  return labelsByRepo;
}

// Covers every label field that changes a score: its identity, its verdict and the line hash that the shifted-line
// fallback matches.
export function computeLabelDigest(labelsByRepo: Record<string, Label[]>, repoNames: readonly string[]): string {
  const entries = repoNames
    .flatMap((repo) => {
      const labels = labelsByRepo[repo] ?? [];
      const identities = labelIdentities(repo, labels);
      return labels.map((entry) => `${identities.get(entry)}:${entry.verdict}${entry.code ? `:${entry.code}` : ''}`);
    })
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  return digest(entries.join('\n'));
}

export function findStaleLabelKeys(
  diskKeys: Iterable<string>,
  storedLabels: Readonly<Record<string, boolean>>,
): { missing: string[]; extra: string[] } {
  const onDisk = new Set(diskKeys);
  const inScores = new Set(Object.keys(storedLabels));
  const missing = [...onDisk].filter((key) => !inScores.has(key)).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  const extra = [...inScores].filter((key) => !onDisk.has(key)).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  return { missing, extra };
}

export function readFloorExceptions(): { rule: string }[] {
  return fs.existsSync(FLOOR_EXCEPTIONS_PATH) ? parseJsonFile<{ rule: string }[]>(FLOOR_EXCEPTIONS_PATH) : [];
}

/** The baseline coverage, with the current partial coverage of units the baseline never scanned. */
export function withNewUnitCoverage(
  baseline: StoredScores,
  { scanned, partial, partialStandalone }: Required<Pick<StoredScores, 'scanned' | 'partial' | 'partialStandalone'>>,
): StoredScores {
  const known = new Set(baseline.scanned);
  const added = scanned.filter((unit) => !known.has(unit));
  return {
    ...baseline,
    partial: {
      ...Object.fromEntries(added.flatMap((unit) => (partial[unit] ? [[unit, partial[unit]]] : []))),
      ...baseline.partial,
    },
    partialStandalone: [
      ...(baseline.partialStandalone ?? []),
      ...added.filter((unit) => partialStandalone.includes(unit)),
    ],
  };
}

export function readBaseline(file: string): StoredScores {
  if (!fs.existsSync(file)) return { scanned: [], rules: {} };
  return parseJsonFile<StoredScores>(file);
}
