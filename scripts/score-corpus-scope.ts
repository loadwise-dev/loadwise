// Labelled-scope mode for score-corpus: scan only the workspace packages that hold labelled files.
// A scoped run is a diagnostic shortcut. It can never be promoted, because the findings of the
// unscanned workspaces are missing from every count.
import fs from 'node:fs';
import path from 'node:path';
import { compareText } from '../lib/shared/system/compare-text.js';
import { isRecord } from '../lib/shared/system/is-record.js';
import { parseJsonFile } from '../lib/shared/system/read-json.js';
import type { LabelResult, ScanUnit } from './score-corpus-metrics.js';

export type RepoScope =
  { mode: 'labelled'; workspaces: string[]; uncoveredFiles?: string[] } | { mode: 'full'; reason: string };

const WORKSPACE_YAML = 'pnpm-workspace.yaml';

function trimTrailingSlashes(text: string): string {
  let end = text.length;
  while (end > 0 && text[end - 1] === '/') end--;
  return text.slice(0, end);
}

function toPosix(file: string): string {
  return trimTrailingSlashes(file.replaceAll('\\', '/').replace(/^\.\//, ''));
}

// The text of a `- item` line, or undefined for any other line.
function listItemText(line: string): string | undefined {
  const trimmed = line.trimStart();
  return trimmed.startsWith('-') ? trimmed.slice(1).trim() : undefined;
}

// A `#` preceded by whitespace starts a comment, which takes the whitespace before it along.
function withoutComment(value: string): string {
  for (let hash = value.indexOf('#', 1); hash > 0; hash = value.indexOf('#', hash + 1)) {
    if (!/\s/.test(value[hash - 1])) continue;
    let end = hash;
    while (end > 0 && /\s/.test(value[end - 1])) end--;
    return value.slice(0, end);
  }
  return value;
}

function withoutMatchingQuotes(value: string): string {
  const quote = value[0];
  return value.length >= 2 && (quote === "'" || quote === '"') && value.endsWith(quote) ? value.slice(1, -1) : value;
}

function readPackageWorkspaces(repoDir: string): string[] {
  const manifestPath = path.join(repoDir, 'package.json');
  if (!fs.existsSync(manifestPath)) return [];
  const manifest: unknown = parseJsonFile(manifestPath);
  if (!isRecord(manifest)) return [];
  const declared = manifest.workspaces;
  const patterns = Array.isArray(declared) ? declared : isRecord(declared) ? declared.packages : undefined;
  return Array.isArray(patterns) ? patterns.filter((entry): entry is string => typeof entry === 'string') : [];
}

// Only the top-level `packages:` list matters; this avoids a YAML dependency for one key.
function readPnpmWorkspaces(repoDir: string): string[] {
  const yamlPath = path.join(repoDir, WORKSPACE_YAML);
  if (!fs.existsSync(yamlPath)) return [];
  const patterns: string[] = [];
  let inPackages = false;
  for (const line of fs.readFileSync(yamlPath, 'utf8').split(/\r?\n/)) {
    if (/^packages\s*:/.test(line)) {
      inPackages = true;
      continue;
    }
    if (!inPackages) continue;
    const item = listItemText(line);
    if (item !== undefined) {
      const value = withoutMatchingQuotes(withoutComment(item));
      if (value) patterns.push(value);
      continue;
    }
    if (line.trim() && !line.trim().startsWith('#')) inPackages = false;
  }
  return patterns;
}

export function declaredWorkspacePatterns(repoDir: string): string[] {
  return [...new Set([...readPackageWorkspaces(repoDir), ...readPnpmWorkspaces(repoDir)])];
}

function globToRegExp(pattern: string): RegExp {
  const parts = toPosix(pattern)
    .split('/')
    .map((segment) =>
      segment === '**'
        ? '(?:[^/]+/)*[^/]+'
        : segment
            .replaceAll(/[.+^${}()|[\]\\]/g, String.raw`\$&`)
            .replaceAll('*', '[^/]*')
            .replaceAll('?', '[^/]'),
    );
  // A trailing `/**` also covers the directory itself, as in pnpm.
  const source = parts.join('/').replace(/\/\(\?:\[\^\/\]\+\/\)\*\[\^\/\]\+$/, '(?:/(?:[^/]+/)*[^/]+)?');
  return new RegExp(`^${source}$`);
}

export function isDeclaredWorkspace(directory: string, patterns: readonly string[]): boolean {
  const relative = toPosix(directory);
  if (!relative) return false;
  const included = patterns.filter((pattern) => !pattern.startsWith('!'));
  const excluded = patterns.filter((pattern) => pattern.startsWith('!')).map((pattern) => pattern.slice(1));
  return (
    included.some((pattern) => globToRegExp(pattern).test(relative)) &&
    !excluded.some((pattern) => globToRegExp(pattern).test(relative))
  );
}

/** The closest ancestor directory of `file` with a package.json that is a declared workspace. */
export function nearestWorkspace(repoDir: string, file: string, patterns: readonly string[]): string | undefined {
  let directory = path.posix.dirname(toPosix(file));
  while (directory && directory !== '.') {
    if (fs.existsSync(path.join(repoDir, directory, 'package.json')) && isDeclaredWorkspace(directory, patterns))
      return directory;
    directory = path.posix.dirname(directory);
  }
  return undefined;
}

// A scoped run is only an iteration tool, so a few labels outside every workspace are dropped from
// scoring; past either limit the repo scans fully.
export const MAX_UNCOVERED_LABEL_SHARE = 0.2;
export const MAX_UNCOVERED_LABELS = 10;

/**
 * Selects the workspaces holding the labelled files. A repo scans fully when it is excluded, declares
 * no workspaces, has no labels, or has more than 20% (or more than 10) of its labels outside every
 * declared workspace. Otherwise those labels' files are listed as uncovered.
 */
export function selectLabelledScope(repoDir: string, labelledFiles: readonly string[], excluded: boolean): RepoScope {
  if (excluded) return { mode: 'full', reason: 'listed in scope-exclusions.json' };
  if (!labelledFiles.length) return { mode: 'full', reason: 'no labels' };
  const patterns = declaredWorkspacePatterns(repoDir);
  if (!patterns.length) return { mode: 'full', reason: 'no declared workspaces' };
  const workspaces = new Set<string>();
  const uncovered: string[] = [];
  for (const file of labelledFiles) {
    const workspace = nearestWorkspace(repoDir, file, patterns);
    if (workspace) workspaces.add(workspace);
    else uncovered.push(file);
  }
  if (uncovered.length > MAX_UNCOVERED_LABELS || uncovered.length > labelledFiles.length * MAX_UNCOVERED_LABEL_SHARE)
    return {
      mode: 'full',
      reason: `${uncovered.length} of ${labelledFiles.length} labels are outside every workspace (first: ${uncovered[0]})`,
    };
  if (!workspaces.size) return { mode: 'full', reason: 'no label inside a declared workspace' };
  return {
    mode: 'labelled',
    workspaces: [...workspaces].sort(compareText),
    ...(uncovered.length && { uncoveredFiles: [...new Set(uncovered)].sort(compareText) }),
  };
}

export function readScopeExclusions(file: string): Set<string> {
  if (!fs.existsSync(file)) return new Set();
  const names: unknown = parseJsonFile(file);
  if (!Array.isArray(names) || !names.every((name) => typeof name === 'string'))
    throw new Error('scope-exclusions.json must be an array of repository names.');
  return new Set(names);
}

/** The `--workspace` arguments for a scan; `./` keeps a top-level directory from reading as a package name. */
export function workspaceArguments(scope: RepoScope | undefined): string[] {
  if (scope?.mode !== 'labelled') return [];
  return scope.workspaces.flatMap((workspace) => ['--workspace', `./${workspace}`]);
}

export function isScopedRun(scopes: Readonly<Record<string, RepoScope>> | undefined): boolean {
  return Boolean(scopes) && Object.keys(scopes ?? {}).length > 0;
}

export function scopedRepos(scopes: Readonly<Record<string, RepoScope>> | undefined): Set<string> {
  return new Set(
    Object.entries(scopes ?? {})
      .filter(([, scope]) => scope.mode === 'labelled')
      .map(([repo]) => repo),
  );
}

export const SCOPED_REFUSAL =
  'This run is scoped to labelled workspaces and is not comparable with full scans. It cannot be promoted or used with --strict, --write-scores or --scorecard.';

export interface ScopeDifference {
  repo: string;
  label: string;
  scoped: string;
  full: string;
}

function outcomeText(result: LabelResult | undefined): string {
  if (!result) return 'not scored';
  if (result.ambiguous) return 'ambiguous';
  return result.present ? 'present' : 'absent';
}

/** Every label whose outcome differs between a scoped and a full run. */
export function compareLabelOutcomes(scoped: readonly LabelResult[], full: readonly LabelResult[]): ScopeDifference[] {
  const scopedByKey = new Map(scoped.map((result) => [result.key, result]));
  const fullByKey = new Map(full.map((result) => [result.key, result]));
  const differences: ScopeDifference[] = [];
  for (const key of new Set([...scopedByKey.keys(), ...fullByKey.keys()])) {
    const scopedResult = scopedByKey.get(key);
    const fullResult = fullByKey.get(key);
    if (outcomeText(scopedResult) === outcomeText(fullResult)) continue;
    const present = scopedResult ?? fullResult;
    if (!present) continue;
    const { repo, label } = present;
    differences.push({
      repo,
      label: `${label.pillar}/${label.ruleId} ${label.file}:${label.line} [${label.verdict}]`,
      scoped: outcomeText(scopedResult),
      full: outcomeText(fullResult),
    });
  }
  return differences.sort((left, right) => (`${left.repo} ${left.label}` < `${right.repo} ${right.label}` ? -1 : 1));
}

function uncoveredFilesOf(scopes: Readonly<Record<string, RepoScope>> | undefined, repo: string): ReadonlySet<string> {
  const scope = scopes?.[repo];
  return new Set(scope?.mode === 'labelled' ? scope.uncoveredFiles : []);
}

/** Splits labels into those a scoped run can score and the keys of those outside its workspaces. */
export function excludeUncoveredLabels<Entry extends { file: string }>(
  labelsByRepo: Readonly<Record<string, readonly Entry[]>>,
  scopes: Readonly<Record<string, RepoScope>> | undefined,
  keyOf: (repo: string, label: Entry) => string,
): { scoredLabels: Record<string, Entry[]>; uncoveredLabels: string[] } {
  const scoredLabels: Record<string, Entry[]> = {};
  const uncoveredLabels: string[] = [];
  for (const [repo, labels] of Object.entries(labelsByRepo)) {
    const uncoveredFiles = uncoveredFilesOf(scopes, repo);
    scoredLabels[repo] = [];
    for (const label of labels) {
      if (uncoveredFiles.has(label.file)) uncoveredLabels.push(keyOf(repo, label));
      else scoredLabels[repo].push(label);
    }
  }
  return { scoredLabels, uncoveredLabels };
}

interface ComparedBatch {
  units: readonly Pick<ScanUnit, 'repo' | 'pillar' | 'unparsedFiles' | 'standaloneOnly'>[];
  skipped: readonly string[];
  scopes?: Readonly<Record<string, RepoScope>>;
}

/**
 * Why a scoped and a full batch cannot be compared: the first must be a --labelled-scope run and the second a full
 * one, and both must hold a complete report for exactly the same repositories and checkers.
 */
export function scopeComparisonProblems(scoped: ComparedBatch, full: ComparedBatch): string[] {
  const problems: string[] = [];
  if (!isScopedRun(scoped.scopes)) problems.push('The --from batch is not a --labelled-scope run.');
  if (isScopedRun(full.scopes)) problems.push('The --compare-scope batch is scoped; it must be a full scan.');
  const unitNames = ({ units }: ComparedBatch) => units.map(({ repo, pillar }) => `${repo}.${pillar}`).sort();
  for (const [role, batch] of [
    ['scoped', scoped],
    ['full', full],
  ] as const) {
    if (!batch.units.length) problems.push(`The ${role} batch has no usable reports.`);
    for (const note of batch.skipped) problems.push(`The ${role} batch is incomplete: ${note}`);
    for (const unit of batch.units) {
      if (unit.unparsedFiles || unit.standaloneOnly)
        problems.push(`The ${role} batch is incomplete: ${unit.repo}.${unit.pillar} has partial coverage.`);
    }
  }
  if (JSON.stringify(unitNames(scoped)) !== JSON.stringify(unitNames(full)))
    problems.push('The two batches cover different repositories or checkers.');
  return problems;
}
