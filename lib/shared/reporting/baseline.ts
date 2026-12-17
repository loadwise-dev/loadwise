// Baselines let a team adopt loadwise on existing code: --write-baseline records today's findings, --baseline hides
// them so only new ones are reported. One file holds a section per pillar, so `loadwise check` and the single-pillar
// commands share it. (The migrations baseline is a different, per-file hash format and stays in perf/migrations.)
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { writeFileAtomic } from '../system/atomic-write.js';
import { FileClaimBusy, withFileClaim } from '../system/file-claim.js';
import { fileKey } from '../system/file-key.js';
import { realTarget } from '../system/real-target.js';
import { impactRank } from './impact-levels.js';
import { errorCode } from '../system/error-code.js';
import { isPathInsideOrEqual } from '../system/path-inside.js';
import type { Finding, SkippedFile } from '../types.js';
import type {
  BaselineCount,
  BaselineDocument,
  BaselineEntry,
  BaselineFiltered,
  BaselineFlagOptions,
  BaselineOption,
  BaselineRunOptions,
  BaselineScope,
  BaselineWritten,
  FindingKey,
} from '../types/baseline.js';
import type { PillarName } from '../types/pillar-name.js';
import { pillarOfRule, rulesByPillar } from '../rule-registry.js';
import { extractBaselineFlags } from './baseline-flags.js';
import { normalizedBaselineLines } from './baseline-lines.js';
import { createContextFingerprintReader } from '../analysis/context-fingerprint.js';
import { findingBaseIds } from '../../performance/cli/finding-ids.js';
import { discoverWorkspaces } from '../workspaces.js';
import { relativePosix } from '../system/posix-path.js';

type FindingKeys = (findings: Finding[]) => FindingKey[];
type OutsideScan = (entry: { ruleId: string; file: string }) => boolean;

interface ApplyBaselineInput {
  declarativeRules?: readonly { ruleId: string }[];
  options: BaselineRunOptions;
  pillar: PillarName;
  findings: Finding[];
  skippedFiles?: readonly SkippedFile[];
  projectRoot: string;
  absoluteFileOf: (finding: Finding) => string;
  /** The folder the finding ids were computed against. */
  idRoot?: string;
}

/** The command-line values that decide whether a scan is partial. */
interface BaselineScanValues {
  staged?: boolean;
  'changed-since'?: string;
  workspace?: readonly string[];
  ignore?: readonly string[];
  'min-impact'?: string;
  graph?: unknown;
}

const DEFAULT_BASELINE_NAME = 'loadwise-baseline.json';
const BASELINE_VERSION = 1;
const BOM_PATTERN = new RegExp('^' + String.fromCharCode(0xfeff));

// An explicit file is relative to the working directory; the default sits in the project root.
function resolveBaselineFile(option: BaselineOption, projectRoot: string): string {
  return option.file === undefined
    ? path.join(path.resolve(projectRoot), DEFAULT_BASELINE_NAME)
    : path.resolve(option.file);
}

const entryKeyFields = ['ruleId', 'file', 'fingerprint'];

function isPlainObject(value: unknown): value is object {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isBaselineCount(value: unknown): value is BaselineCount {
  return (
    isPlainObject(value) &&
    entryKeyFields.every((field) => typeof Reflect.get(value, field) === 'string') &&
    typeof Reflect.get(value, 'count') === 'number'
  );
}

// A hand-edited or badly merged section would otherwise fail later with a TypeError that does not
// name the baseline file.
function isBaselineSection(value: unknown): boolean {
  if (!isPlainObject(value)) return false;
  const findings: unknown = Reflect.get(value, 'findings');
  return findings === undefined || (Array.isArray(findings) && findings.every(isBaselineCount));
}

function isBaselineDocument(value: unknown): value is BaselineDocument {
  return (
    isPlainObject(value) &&
    'version' in value &&
    value.version === BASELINE_VERSION &&
    'pillars' in value &&
    isPlainObject(value.pillars) &&
    Object.values(value.pillars).every(isBaselineSection)
  );
}

function readDocument(baselineFile: string, target = baselineFile): BaselineDocument | undefined {
  let raw: string;
  try {
    raw = fs.readFileSync(target, 'utf8').replace(BOM_PATTERN, '');
  } catch (error) {
    if (errorCode(error) === 'ENOENT') return undefined;
    throw error;
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    throw new Error('Baseline file contains invalid JSON: ' + baselineFile);
  }
  if (!isBaselineDocument(parsed)) {
    throw new Error(`Baseline must be { "version": ${BASELINE_VERSION}, "pillars": { ... } }: ${baselineFile}`);
  }
  return parsed;
}

// The fallback fingerprint of each source line, read once per file for the whole findings list.
function contextFingerprints(located: readonly { file?: unknown; line?: number }[]) {
  const requested = new Map<string, Set<number>>();
  for (const { file, line } of located) {
    if (typeof file !== 'string' || !line) continue;
    const lines = requested.get(file) ?? new Set<number>();
    lines.add(line);
    requested.set(file, lines);
  }
  return createContextFingerprintReader(requested);
}

const withoutSuffix = (id: string | undefined): string => (id ?? '').replace(/-\d+$/, '');

// Baselines use normalized tokens for source lines, with exact-text aliases for existing entries.
// The file is relative to the baseline or, for older fingerprints, the original report root.
// Counts per key make N existing copies allow N findings.
function createFindingKeys(
  baselineFile: string,
  absoluteFileOf: (finding: Finding) => string,
  idRoot: string | undefined,
): FindingKeys {
  const baseDirectory = path.dirname(baselineFile);
  const legacyRoot = idRoot !== undefined && path.resolve(idRoot) !== baseDirectory ? path.resolve(idRoot) : undefined;
  return (findings: Finding[]) => {
    const located = findings.map((finding: Finding) => ({
      ruleId: finding.ruleId,
      line: finding.line,
      target: finding.target,
      file: typeof finding.file === 'string' ? absoluteFileOf(finding) : finding.file,
    }));
    // Source-independent findings use their reported ids.
    const baseIds = (root: string, normalizedLine?: ReturnType<typeof normalizedBaselineLines>): string[] =>
      findingBaseIds(located, root, normalizedLine).map((base: string, index: number) =>
        typeof findings[index].file === 'string' ? base : withoutSuffix(findings[index].id),
      );
    const fingerprints = baseIds(baseDirectory, normalizedBaselineLines(located));
    const exact = baseIds(baseDirectory);
    const legacy = legacyRoot === undefined ? exact : baseIds(legacyRoot);
    const contexts = contextFingerprints(located);
    return findings.map((finding: Finding, index: number) => {
      const reportedId = withoutSuffix(finding.id);
      const sourceLine = typeof finding.file === 'string' && (finding.line ?? 0) > 0;
      // With no row text, two file-level findings can only be distinguished by their reported ids.
      const useReportedId = !sourceLine && legacyRoot === undefined;
      const file = located[index].file;
      const key = {
        ruleId: finding.ruleId,
        file: typeof file === 'string' ? relativePosix(baseDirectory, file) : '',
        fingerprint: useReportedId ? reportedId : fingerprints[index],
      };
      const aliases = new Set(useReportedId ? [] : [exact[index], legacy[index]]);
      if (!sourceLine || idRoot === undefined) aliases.add(reportedId);
      aliases.delete(key.fingerprint);
      const context = typeof file === 'string' ? contexts(file, finding.line, finding.column) : undefined;
      return {
        key,
        legacyKeys: [...aliases].map((fingerprint) => ({ ...key, fingerprint })),
        ...(context && { context }),
      };
    });
  };
}

// Recorded entries that carry a context fingerprint, by rule, file and that fingerprint, as primary key texts.
function entriesByContext(document: BaselineDocument, pillar: PillarName): Map<string, string[]> {
  const index = new Map<string, string[]>();
  for (const entry of recordedEntries(document, pillar)) {
    for (const context of recordedContexts(entry)) {
      const text = contextKeyText(entry, context);
      index.set(text, [...(index.get(text) ?? []), keyText(entry)]);
    }
  }
  return index;
}

// A kept row in the current shape: an older single `context` becomes the `contexts` list.
function currentShape(entry: BaselineCount): BaselineCount {
  const { context: _legacy, ...rest } = entry;
  const contexts = recordedContexts(entry);
  return contexts.length ? { ...rest, contexts: contexts.sort(compareText) } : rest;
}

// Older baselines recorded one context per row; newer ones one per distinct occurrence.
function recordedContexts(entry: BaselineCount): string[] {
  const contexts = Array.isArray(entry.contexts)
    ? entry.contexts.filter((context): context is string => typeof context === 'string')
    : [];
  if (typeof entry.context === 'string' && !contexts.includes(entry.context)) contexts.push(entry.context);
  return contexts;
}

const contextKeyText = ({ ruleId, file }: Pick<BaselineEntry, 'ruleId' | 'file'>, context: string): string =>
  [ruleId, file, 'context', context].join('\0');

const keyText = ({ ruleId, file, fingerprint }: BaselineEntry): string => [ruleId, file, fingerprint].join('\0');

// Code-point order: localeCompare depends on the machine's locale and ICU data, so two machines
// would write the same entries in different orders.
function compareText(left: string, right: string): number {
  if (left === right) return 0;
  return left < right ? -1 : 1;
}

function compareEntries(left: BaselineEntry, right: BaselineEntry): number {
  return (
    compareText(left.ruleId, right.ruleId) ||
    compareText(left.file, right.file) ||
    compareText(left.fingerprint, right.fingerprint)
  );
}

// Folders of the --workspace packages, or undefined when the scan was not limited to some of them.
function selectedWorkspaceDirectories(
  projectRoot: string,
  selectors: readonly string[] | undefined,
): string[] | undefined {
  if (!selectors?.length) return undefined;
  const { packages, withoutConfig } = discoverWorkspaces(projectRoot, selectors);
  return [...packages, ...withoutConfig].map(({ directory }) => directory);
}

// Scanned files or folders limit the scan only when none of them holds the baseline's folder.
function limitedToPaths(baselineFile: string, scope: BaselineScope | undefined): boolean {
  const paths = scope?.paths ?? [];
  return paths.length > 0 && !paths.some((scanned: string) => isPathInsideOrEqual(scanned, path.dirname(baselineFile)));
}

// Whether a recorded entry lies outside what this scan could report: a workspace it skipped, files
// or folders it was not given, a rule its --ignore dropped, or a rule below its --min-impact. Such
// entries survive --write-baseline.
function createOutsideScan(
  baselineFile: string,
  pillar: PillarName,
  scope: BaselineScope | undefined,
  projectRoot: string,
  declarativeRules: ApplyBaselineInput['declarativeRules'],
): OutsideScan {
  if (!scope) return () => false;
  const workspaces = selectedWorkspaceDirectories(projectRoot, scope.workspaces);
  const scannedPaths = limitedToPaths(baselineFile, scope) ? scope.paths : undefined;
  const ignored = new Set(scope.ignoredRules);
  const impactByRule = scope.minImpact === undefined ? undefined : rulesByPillar[pillar].impactByRule;
  // Declarative imports have low impact regardless of their configured warning level.
  // Preserve rules from unavailable packs because this scan could not evaluate them.
  const projectRules = new Set(declarativeRules?.map(({ ruleId }) => ruleId));
  const baseDirectory = path.dirname(baselineFile);
  const inAny = (directories: readonly string[], file: string): boolean =>
    directories.some((directory: string) => isPathInsideOrEqual(directory, path.resolve(baseDirectory, file)));
  return ({ ruleId, file }) =>
    ignored.has(ruleId) ||
    (impactByRule !== undefined &&
      impactRank(projectRules.has(ruleId) ? 'low' : impactByRule[ruleId]) < impactRank(scope.minImpact)) ||
    (workspaces !== undefined && !inAny(workspaces, file)) ||
    (scannedPaths !== undefined && !inAny(scannedPaths, file));
}

const lockRetryDelaysMs = [10, 20, 40, 80, 160, 320];
const lockWait = new Int32Array(new SharedArrayBuffer(Int32Array.BYTES_PER_ELEMENT));

// Use the same target claim as project edits. A competing pillar must read the latest snapshot
// only after the previous writer has published its section.
function refreshBaseline(file: string, update: (document: BaselineDocument | undefined) => BaselineDocument): void {
  const target = realTarget(file);
  const directory = path.dirname(target);
  fs.mkdirSync(directory, { recursive: true });
  const key = createHash('sha256').update(fileKey(target)).digest('hex');
  const claim = `.loadwise-${key}.reversal-active.lock`;
  for (let attempt = 0; ; attempt++) {
    try {
      return withFileClaim(directory, claim, () => {
        const updated = update(readDocument(file, target));
        writeFileAtomic(target, JSON.stringify(updated, null, 2) + '\n');
      });
    } catch (error) {
      if (!(error instanceof FileClaimBusy) || attempt >= lockRetryDelaysMs.length) throw error;
      Atomics.wait(lockWait, 0, 0, lockRetryDelaysMs[attempt]);
    }
  }
}

// Replaces one pillar's section and keeps the others, so pillars can be baselined one at a time.
// Entries outside a partial scan's scope are kept, so baselining one workspace or rule set leaves
// the rest recorded.
function updatedPillarBaseline(
  document: BaselineDocument | undefined,
  pillar: PillarName,
  findings: Finding[],
  findingKeys: FindingKeys,
  { isOutsideScan, skippedFiles }: { isOutsideScan: OutsideScan; skippedFiles: readonly SkippedFile[] },
): BaselineDocument {
  if (document && skippedFiles.length && (document.pillars[pillar] || recordedEntries(document, pillar).length))
    throw new Error(
      `Cannot refresh the ${pillar} baseline because the scan skipped ${skippedFiles[0].file}. Resolve skipped files and retry.`,
    );
  const counts = new Map<string, BaselineCount>();
  for (const { key, context } of findingKeys(findings)) {
    const entry = counts.get(keyText(key)) ?? { ...key, count: 0 };
    entry.count++;
    if (context && !entry.contexts?.includes(context))
      entry.contexts = [...(entry.contexts ?? []), context].sort(compareText);
    counts.set(keyText(key), entry);
  }
  for (const entry of document ? recordedEntries(document, pillar, 'refresh') : []) {
    if (isOutsideScan(entry) && !counts.has(keyText(entry))) counts.set(keyText(entry), currentShape(entry));
  }
  // Only the new owner can tell whether a moved entry was in scope for its refresh.
  for (const entry of document?.pillars[pillar]?.findings ?? []) {
    const owner = pillarOfRule(entry.ruleId);
    if (owner && owner !== pillar) counts.set(keyText(entry), currentShape(entry));
  }
  const entries = [...counts.values()].sort(compareEntries);
  const pillars: BaselineDocument['pillars'] = { ...document?.pillars, [pillar]: { findings: entries } };
  for (const [name, section] of Object.entries(pillars)) {
    if (name === pillar || !section?.findings) continue;
    section.findings = section.findings.filter(({ ruleId }) => pillarOfRule(ruleId) !== pillar);
  }
  const sorted = Object.fromEntries(Object.entries(pillars).sort(([left], [right]) => compareText(left, right)));
  return { version: BASELINE_VERSION, pillars: sorted };
}

function sectionEntries(document: BaselineDocument, section: string): BaselineCount[] {
  return document.pillars[section]?.findings ?? [];
}

// The entries that judge a pillar's findings. A rule that moved to another pillar (reliability took
// rules from performance and maintainability) was recorded under its old section, so those entries
// count for the pillar that owns the rule now until that pillar writes a section of its own, and no
// longer count, even as stale, for the old one.
function recordedEntries(
  document: BaselineDocument,
  pillar: PillarName,
  mode: 'filter' | 'refresh' = 'filter',
): BaselineCount[] {
  const own = sectionEntries(document, pillar).filter(({ ruleId }) => (pillarOfRule(ruleId) ?? pillar) === pillar);
  // A partial refresh migrates out-of-scope entries even when the new owner already has a section.
  if (mode === 'filter' && document.pillars[pillar] !== undefined) return own;
  const moved = Object.keys(document.pillars)
    .filter((section) => section !== pillar)
    .flatMap((section) => sectionEntries(document, section))
    .filter(({ ruleId }) => pillarOfRule(ruleId) === pillar);
  return [...own, ...moved];
}

// Matches findings to a pillar's recorded entries: `fresh` holds the findings no entry accounts for, and `remaining`
// the recorded copies per entry key that no finding claimed. Filtering and pruning both read it.
function matchRecordedEntries(
  document: BaselineDocument,
  pillar: PillarName,
  findings: Finding[],
  findingKeys: FindingKeys,
): { fresh: Finding[]; remaining: Map<string, number> } {
  const remaining = new Map<string, number>();
  for (const entry of recordedEntries(document, pillar)) {
    if (!Number.isInteger(entry.count) || entry.count <= 0) continue;
    const key = keyText(entry);
    remaining.set(key, (remaining.get(key) ?? 0) + entry.count);
  }
  const keys = findingKeys(findings);
  // Primary fingerprints claim their entries first so the context fallback never takes an entry another finding matches exactly.
  const unmatched: number[] = [];
  findings.forEach((_finding: Finding, index: number) => {
    const { key, legacyKeys } = keys[index];
    const matched = [key, ...legacyKeys].map(keyText).find((text) => (remaining.get(text) ?? 0) > 0);
    if (matched) remaining.set(matched, (remaining.get(matched) ?? 0) - 1);
    else unmatched.push(index);
  });
  const byContext = entriesByContext(document, pillar);
  const fresh: Finding[] = [];
  for (const index of unmatched) {
    const { key, context } = keys[index];
    const candidates = context === undefined ? undefined : byContext.get(contextKeyText(key, context));
    const fallback = candidates?.find((text) => (remaining.get(text) ?? 0) > 0);
    if (fallback) remaining.set(fallback, (remaining.get(fallback) ?? 0) - 1);
    else fresh.push(findings[index]);
  }
  return { fresh, remaining };
}

// Removes findings the baseline accounts for. `stale` counts recorded findings that no longer
// occur; they leave the file only on the next --write-baseline.
function filterPillarBaseline(
  baselineFile: string,
  pillar: PillarName,
  findings: Finding[],
  findingKeys: FindingKeys,
  partialScan: boolean,
): BaselineFiltered {
  const document = readDocument(baselineFile);
  if (!document) throw new Error(`Baseline not found: ${baselineFile}. Create it with --write-baseline.`);
  const { fresh, remaining } = matchRecordedEntries(document, pillar, findings, findingKeys);
  const stale = partialScan ? null : [...remaining.values()].reduce((total, count) => total + count, 0);
  return { findings: fresh, hidden: findings.length - fresh.length, stale };
}

/** What pruning removed from one pillar's section. `findings` counts recorded copies; `entries` counts rows. */
interface BaselinePruned {
  entries: number;
  findings: number;
}

// Keeps each recorded row only for as many findings as still match it, so a count of 3 with 1 remaining occurrence
// becomes 1, like a fresh --write-baseline would record. Rows of rules that another pillar owns now are not this
// scan's to judge and stay, and so do rows for files outside a scan of a narrower folder than the baseline's.
function prunedPillarBaseline(
  document: BaselineDocument,
  pillar: PillarName,
  findings: Finding[],
  findingKeys: FindingKeys,
  isOutsideScan: OutsideScan,
): { document: BaselineDocument; pruned: BaselinePruned } {
  const pruned: BaselinePruned = { entries: 0, findings: 0 };
  const recorded = document.pillars[pillar]?.findings;
  if (!recorded) return { document, pruned };
  const { remaining } = matchRecordedEntries(document, pillar, findings, findingKeys);
  const kept: BaselineCount[] = [];
  for (const entry of recorded) {
    if ((pillarOfRule(entry.ruleId) ?? pillar) !== pillar || isOutsideScan(entry)) {
      kept.push(entry);
      continue;
    }
    const text = keyText(entry);
    const unclaimed = remaining.get(text) ?? 0;
    // A malformed count never matches anything, so the whole row is stale.
    const valid = Number.isInteger(entry.count) && entry.count > 0;
    const removed = valid ? Math.min(entry.count, unclaimed) : Math.max(entry.count, 0);
    remaining.set(text, unclaimed - (valid ? removed : 0));
    if (removed === 0 && valid) {
      kept.push(entry);
      continue;
    }
    pruned.entries++;
    pruned.findings += removed;
    if (valid && removed < entry.count) kept.push({ ...entry, count: entry.count - removed });
  }
  const pillars = { ...document.pillars, [pillar]: { ...document.pillars[pillar], findings: kept } };
  return { document: { ...document, pillars }, pruned };
}

interface PruneBaselineInput {
  /** The explicit baseline file, or undefined for the project's default. */
  file: string | undefined;
  pillar: PillarName;
  findings: Finding[];
  skippedFiles?: readonly SkippedFile[];
  projectRoot: string;
  absoluteFileOf: (finding: Finding) => string;
  idRoot: string;
  /** The absolute folder the scan read; entries outside it are kept when it is narrower than the baseline's folder. */
  scannedDirectory: string;
  dryRun: boolean;
}

// Removes the recorded findings that a full scan no longer reports from one pillar's section; with `dryRun` the
// file is left alone. The scan must have read every file, or a skipped file's entries would look stale.
function pruneBaseline(input: PruneBaselineInput): BaselinePruned & { file: string } {
  const { pillar, findings, skippedFiles = [], projectRoot, absoluteFileOf, idRoot, scannedDirectory, dryRun } = input;
  const file = resolveBaselineFile(input.file === undefined ? {} : { file: input.file }, projectRoot);
  if (skippedFiles.length)
    throw new Error(
      `Cannot prune the ${pillar} baseline because the scan skipped ${skippedFiles[0].file}. Resolve skipped files and retry.`,
    );
  const findingKeys = createFindingKeys(file, absoluteFileOf, idRoot);
  const scope = { paths: [path.resolve(scannedDirectory)], workspaces: [], ignoredRules: [] };
  const isOutsideScan = createOutsideScan(file, pillar, scope, projectRoot, undefined);
  const prune = (document: BaselineDocument | undefined) => {
    if (!document) throw new Error(`Baseline not found: ${file}. Create it with --write-baseline.`);
    return prunedPillarBaseline(document, pillar, findings, findingKeys, isOutsideScan);
  };
  if (dryRun) {
    const document = readDocument(file);
    return { ...prune(document).pruned, file };
  }
  let pruned: BaselinePruned = { entries: 0, findings: 0 };
  refreshBaseline(file, (document) => {
    const result = prune(document);
    pruned = result.pruned;
    return result.document;
  });
  return { ...pruned, file };
}

// Returns undefined without baseline flags, { written, file } after --write-baseline, or the
// filtered result.
// `idRoot` is the folder the finding ids were computed against.
function applyBaselineOptions({
  declarativeRules,
  options,
  pillar,
  findings,
  skippedFiles = [],
  projectRoot,
  absoluteFileOf,
  idRoot,
}: ApplyBaselineInput): BaselineWritten | BaselineFiltered | undefined {
  if (options.baseline && options.writeBaseline) throw new Error('Choose either --baseline or --write-baseline.');
  const option = options.writeBaseline ?? options.baseline;
  if (!option) return undefined;
  const file = resolveBaselineFile(option, projectRoot);
  const findingKeys = createFindingKeys(file, absoluteFileOf, idRoot);
  if (options.writeBaseline) {
    const isOutsideScan = createOutsideScan(file, pillar, options.scope, projectRoot, declarativeRules);
    refreshBaseline(file, (document) =>
      updatedPillarBaseline(document, pillar, findings, findingKeys, { isOutsideScan, skippedFiles }),
    );
    return { written: findings.length, file };
  }
  const partialScan = options.partialScan || skippedFiles.length > 0 || limitedToPaths(file, options.scope);
  return filterPillarBaseline(file, pillar, findings, findingKeys, partialScan);
}

// `scannedPaths` are the absolute files or folders the scan was limited to, if any.
function baselineForScan(
  options: BaselineFlagOptions,
  values: BaselineScanValues,
  scannedPaths: readonly string[] = [],
): BaselineRunOptions {
  const partialScan = Boolean(
    values.staged ||
    values['changed-since'] !== undefined ||
    values.workspace?.length ||
    values.ignore?.length ||
    values['min-impact'] ||
    values.graph,
  );
  // A maint --graph scan reads an import graph whose scope is not a set of paths; a baseline
  // written from it still replaces the whole section.
  const scope = {
    paths: scannedPaths,
    workspaces: values.workspace ?? [],
    ignoredRules: values.ignore ?? [],
    minImpact: values['min-impact'],
  };
  return { ...options, partialScan, scope };
}

function baselineNoteLines({ hidden, stale }: { hidden: number; stale: number | null }): string[] {
  const lines = [`${hidden} baseline findings hidden.`];
  if (stale === null)
    lines.push('Checking for stale baseline entries requires a full scan with the original settings.');
  else if (stale)
    lines.push(
      `${stale} stale baseline entries were absent from this scan. Check the original scan settings before refreshing the baseline.`,
    );
  return lines;
}

export {
  applyBaselineOptions,
  baselineForScan,
  baselineNoteLines,
  extractBaselineFlags,
  pruneBaseline,
  resolveBaselineFile,
};
export type { BaselinePruned };
