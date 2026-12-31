// `loadwise agent triage`: scans the project and lists the findings that need a judgement only project context can
// give, each with its code, a decision checklist and the outcome shape `agent verify --outcomes` accepts. Verdicts
// saved with `agent verify --save` hold matching findings back on later scans until the flagged line changes.
import path from 'node:path';
import { parseArgs } from 'node:util';
import { pillars } from '../reporting/pillars.js';
import { spawnChecker } from '../reporting/spawn-checker.js';
import { reportNames } from '../reporting/checker-names.js';
import { isNotApplicable, reportedSkipCount } from '../reporting/scan-response.js';
import { verification } from '../reporting/confidence.js';
import { decisionCriteria } from '../reporting/triage-criteria.js';
import { isDefaultHidingReason } from '../review-first-rules.js';
import { isRecord } from '../system/is-record.js';
import { parseEngineJson } from '../system/parse-engine-json.js';
import { forgetReviewOutcomes } from '../fix/fix-history.js';
import { findProjectRoot } from '../fix/history-store.js';
import { primeVerdictContexts, reasonPrefix, rememberedVerdicts, sourceFingerprint } from './remembered-verdicts.js';
import { isCredentialRule, redactExcerpt, withheldExcerptReason } from './excerpt-redaction.js';
import { relativePosix } from '../system/posix-path.js';
import { terminalSafe } from '../system/terminal-safe.js';
import { readJson } from './agent-verify.js';
import { formatSuggestions, savedFalsePositives, siteKey, suggestModels } from './model-suggestions.js';
import type { FalsePositiveVerdict, ModelSuggestion, TraceSite } from './model-suggestions.js';
import type { Finding, Pillar } from '../types.js';

/** A finding an agent should verify against the project before acting on it. */
interface TriageItem {
  id: string;
  checker: Pillar;
  ruleId: string;
  file: string;
  line: number;
  column?: number;
  message: string;
  /** True when the rule is hidden by default: not yet admitted by evidence, or usually wrong without context. */
  reviewFirst: boolean;
  /** Lines that may hold a credential are redacted; `withheld` explains an excerpt left out entirely. */
  excerpt: { startLine: number; lines: string[]; withheld?: string };
  /**
   * The flagged line's hashes when the report was made. `agent verify --save` remembers a verdict only while they
   * still match, so a decision about this code never hides code that replaced it. Absent for credential excerpts.
   */
  lineHash?: string;
  contextHash?: string;
  checklist: string[];
}

interface TriageReport {
  version: 1;
  checkers: Pillar[];
  /** Named `findings` so the triage report itself can be passed to `agent verify`. */
  findings: TriageItem[];
  /** Findings held back by an earlier agent verdict whose flagged line is unchanged. */
  remembered: number;
  /** `security.models` entries to review, never applied: helpers that several false-positive verdicts go through. */
  modelSuggestions: ModelSuggestion[];
  incompleteCheckers: Pillar[];
  skippedFiles?: number;
  skippedFilesByChecker?: Partial<Record<Pillar, number>>;
  outcome: typeof outcomeShape;
}

interface TriageOptions {
  checkers: readonly Pillar[];
  includeReviewFirst: boolean;
  /** The folder triage paths are relative to. */
  fileBase: string;
  /** The folder each checker's finding paths are relative to, when it is not fileBase (maintainability's scan root). */
  findingRoots?: Partial<Record<Pillar, string>>;
  /** Ids of findings the agent has judged false positives in this session, before they are saved. */
  falsePositiveIds?: ReadonlySet<string>;
}

const usage =
  'Usage: loadwise agent triage [directory] [--json] [--only <checkers>] [--include-review-first]\n' +
  '       [--staged | --uncommitted | --changed-since <git-ref>] [--outcomes <outcomes.json>]\n' +
  '       loadwise agent forget [--rule <rule-id>] [--file <path>]';
const excerptRadius = 8;
// On the fresh holdout, agent verdicts raised the precision of every checker, so every checker's findings are judged.
const judgedCheckers: readonly Pillar[] = ['perf', 'rel', 'maint', 'sec', 'a11y'];
const outcomeShape = {
  statuses: ['fixed', 'verified', 'intentional', 'false-positive', 'deferred'],
  example: {
    outcomes: [{ checker: 'perf', id: '<finding id>', status: 'false-positive', evidence: '<what the code shows>' }],
  },
  record: 'loadwise agent verify --save --outcomes outcomes.json triage.json',
  remembered:
    'Saved false-positive and intentional outcomes hold the finding back on later scans until its line changes.',
} as const;

function isPillar(name: string): name is Pillar {
  return Object.hasOwn(reportNames, name);
}

function selectedCheckers(only: string | undefined): Pillar[] {
  if (only === undefined) return [...judgedCheckers];
  const names = only.split(',').map((name) => name.trim());
  const unknown = names.find((name) => !isPillar(name));
  if (unknown !== undefined)
    throw new Error('Unknown checker in --only: ' + unknown + '. Use perf, rel, maint, sec or a11y.');
  return [...new Set(names.filter(isPillar))];
}

// The lines each file's credential findings flag, by absolute path, so an excerpt around another finding hides them.
type CredentialLines = ReadonlyMap<string, ReadonlySet<number>>;

interface TriageSources {
  credentialLines: CredentialLines;
  snapshot: ReturnType<typeof primeVerdictContexts>;
}

function excerptAt(
  absoluteFile: string,
  line: number,
  ruleId: string,
  credentialLines: CredentialLines,
  lines: readonly string[] | undefined,
): TriageItem['excerpt'] {
  const withheld = withheldExcerptReason(ruleId, absoluteFile);
  if (withheld) return { startLine: line, lines: [], withheld };
  if (!lines) return { startLine: line, lines: [] };
  const startLine = Math.max(1, line - excerptRadius);
  const excerptLines = lines.slice(startLine - 1, line + excerptRadius);
  return { startLine, lines: redactExcerpt(excerptLines, startLine, credentialLines.get(absoluteFile)) };
}

function checklistFor(finding: Finding, checker: Pillar): string[] {
  const { actWhen, skipWhen } = decisionCriteria(finding.ruleId, checker);
  return [verification(finding), 'Act on it when: ' + actWhen, 'Not worth it when: ' + skipWhen];
}

// Every current finding needs judgement; review-first findings join them only when asked for.
function needsJudgement(finding: Pick<Finding, 'contextualReason'>, includeReviewFirst: boolean): boolean {
  if (isDefaultHidingReason(finding.contextualReason)) return includeReviewFirst;
  return !finding.contextualReason;
}

function triageItem(
  finding: Finding,
  checker: Pillar,
  fileBase: string,
  sources: TriageSources,
): TriageItem | undefined {
  if (!finding.id || !finding.file || !finding.line) return;
  const absoluteFile = path.resolve(fileBase, finding.file);
  const source = sources.snapshot(absoluteFile);
  const excerpt = excerptAt(absoluteFile, finding.line, finding.ruleId, sources.credentialLines, source?.lines);
  return {
    id: finding.id,
    checker,
    ruleId: finding.ruleId,
    file: finding.file,
    line: finding.line,
    ...(finding.column && { column: finding.column }),
    message: finding.message,
    reviewFirst: isDefaultHidingReason(finding.contextualReason),
    excerpt,
    // A hash of a credential line could be guessed offline, so withheld excerpts carry none.
    ...(!excerpt.withheld && source && sourceFingerprint(source, finding.line, finding.column)),
    checklist: checklistFor(finding, checker),
  };
}

// Restates a finding's paths relative to fileBase, the one base every triage item, verdict and trace site uses.
function relocated(finding: Finding, findingRoot: string, fileBase: string): Finding {
  if (path.resolve(findingRoot) === path.resolve(fileBase)) return finding;
  const fromBase = (file: string) => relativePosix(fileBase, path.resolve(findingRoot, file));
  return {
    ...finding,
    ...(finding.file && { file: fromBase(finding.file) }),
    ...(finding.trace && { trace: finding.trace.map((step) => ({ ...step, file: fromBase(step.file) })) }),
  };
}

function isFindingList(value: unknown): value is Finding[] {
  return Array.isArray(value) && value.every((finding) => isRecord(finding) && typeof finding.ruleId === 'string');
}

// Where verdicts and triage items will ask for a context hash, so one engine request reads them all.
function sitesToJudge(report: unknown, options: TriageOptions) {
  return options.checkers.flatMap((checker) => {
    const result = isRecord(report) ? report[reportNames[checker]] : undefined;
    if (!isRecord(result) || !isFindingList(result.findings)) return [];
    const findingRoot = options.findingRoots?.[checker] ?? options.fileBase;
    return result.findings.flatMap(({ file, line, column, contextualReason, ruleId, id }) =>
      file && needsJudgement({ contextualReason }, options.includeReviewFirst)
        ? [{ file: path.resolve(findingRoot, file), line, column, ruleId, id }]
        : [],
    );
  });
}

// The places a finding's trace passes through, for saved verdicts that no longer carry them, and the finding itself
// when the agent has just judged it a false positive.
function noteTraceSites(
  finding: Finding,
  options: TriageOptions,
  traceSites: Map<string, TraceSite[]>,
  sessionVerdicts: Map<string, FalsePositiveVerdict>,
): void {
  if (!finding.file || !finding.line) return;
  const flagged = { file: path.resolve(options.fileBase, finding.file), line: finding.line };
  const steps = (finding.trace ?? []).map((step) => ({
    file: path.resolve(options.fileBase, step.file),
    line: step.line,
  }));
  const key = siteKey(finding.ruleId, flagged);
  if (steps.length) traceSites.set(key, steps);
  if (finding.id && options.falsePositiveIds?.has(finding.id))
    sessionVerdicts.set(key, { ruleId: finding.ruleId, sites: [flagged, ...steps] });
}

function suggestionsFor(
  fileBase: string,
  traceSites: ReadonlyMap<string, readonly TraceSite[]>,
  sessionVerdicts: ReadonlyMap<string, FalsePositiveVerdict>,
): ModelSuggestion[] {
  const verdicts = new Map(sessionVerdicts);
  for (const verdict of savedFalsePositives(fileBase, traceSites)) {
    const key = siteKey(verdict.ruleId, verdict.sites[0]);
    if (!verdicts.has(key)) verdicts.set(key, verdict);
  }
  return suggestModels([...verdicts.values()], findProjectRoot(fileBase));
}

/** Queues a finding that needs judgement, keeping confirmed findings apart so they can lead the list. */
function queueForJudgement(
  finding: Finding,
  checker: Pillar,
  options: TriageOptions,
  queues: { confirmed: TriageItem[]; others: TriageItem[] },
  sources: TriageSources,
): void {
  if (!needsJudgement(finding, options.includeReviewFirst)) return;
  const item = triageItem(finding, checker, options.fileBase, sources);
  if (!item) return;
  (finding.confidence === 'confirmed' ? queues.confirmed : queues.others).push(item);
}

// Every credential finding in the report counts, contextual or remembered ones included: the scan saw a credential.
function credentialLinesIn(report: unknown, options: TriageOptions): Map<string, Set<number>> {
  const credentialLines = new Map<string, Set<number>>();
  if (!isRecord(report)) return credentialLines;
  for (const checker of Object.keys(reportNames).filter(isPillar)) {
    const result = report[reportNames[checker]];
    if (!isRecord(result) || !isFindingList(result.findings)) continue;
    const findingRoot = options.findingRoots?.[checker] ?? options.fileBase;
    for (const finding of result.findings) {
      if (!isCredentialRule(finding.ruleId) || !finding.file || !finding.line) continue;
      const absoluteFile = path.resolve(findingRoot, finding.file);
      const lines = credentialLines.get(absoluteFile) ?? new Set<number>();
      credentialLines.set(absoluteFile, lines.add(finding.line));
    }
  }
  return credentialLines;
}

function checkerFindings(result: unknown): { findings: Finding[]; skipped: number | undefined; incomplete: boolean } {
  if (!isRecord(result)) return { findings: [], skipped: 0, incomplete: true };
  const skipped = reportedSkipCount(result.skippedFiles);
  if (!isFindingList(result.findings)) return { findings: [], skipped, incomplete: true };
  return { findings: result.findings, skipped, incomplete: skipped !== 0 };
}

/** Builds the triage report from a combined `check --json --include-contextual` report. */
function buildTriage(report: unknown, options: TriageOptions): TriageReport {
  const triage: TriageReport = {
    version: 1,
    checkers: [...options.checkers],
    findings: [],
    remembered: 0,
    modelSuggestions: [],
    incompleteCheckers: [],
    outcome: outcomeShape,
  };
  const coverage = isRecord(report) ? report._coverage : undefined;
  const malformedCoverage = coverage !== undefined && !isRecord(coverage);
  // A cached report can predate a verdict saved since; apply current verdicts on top of it.
  const sites = sitesToJudge(report, options);
  const remembered = rememberedVerdicts(options.fileBase, { announce: false, findings: sites });
  let skipped = 0;
  const skippedFilesByChecker: Partial<Record<Pillar, number>> = {};
  const traceSites = new Map<string, TraceSite[]>();
  const sessionVerdicts = new Map<string, FalsePositiveVerdict>();
  const confirmedItems: TriageItem[] = [];
  const sources = {
    credentialLines: credentialLinesIn(report, options),
    snapshot: primeVerdictContexts(sites),
  };
  for (const checker of options.checkers) {
    const name = reportNames[checker];
    const result = isRecord(report) ? report[name] : undefined;
    // A checker with nothing to scan, such as accessibility in a project without frontend sources, is complete.
    const checkerCoverage = isRecord(coverage) ? coverage[name] : undefined;
    if (isNotApplicable(name, result, checkerCoverage)) continue;
    const { findings, skipped: skippedByChecker, incomplete } = checkerFindings(result);
    if (incomplete || malformedCoverage || checkerCoverage !== undefined) triage.incompleteCheckers.push(checker);
    if (skippedByChecker) {
      skippedFilesByChecker[checker] = skippedByChecker;
      skipped += skippedByChecker;
    }
    const findingRoot = options.findingRoots?.[checker] ?? options.fileBase;
    for (const reported of findings) {
      const finding = relocated(reported, findingRoot, options.fileBase);
      noteTraceSites(finding, options, traceSites, sessionVerdicts);
      const verdict = finding.contextualReason ? undefined : remembered(finding);
      if (verdict || finding.contextualReason?.startsWith(reasonPrefix)) {
        triage.remembered++;
        continue;
      }
      queueForJudgement(finding, checker, options, { confirmed: confirmedItems, others: triage.findings }, sources);
    }
  }
  // A rule's confirmation is the strongest evidence a hidden finding carries, so those items come first.
  if (confirmedItems.length) triage.findings = confirmedItems.concat(triage.findings);
  if (skipped) {
    triage.skippedFiles = skipped;
    triage.skippedFilesByChecker = skippedFilesByChecker;
  }
  triage.modelSuggestions = suggestionsFor(options.fileBase, traceSites, sessionVerdicts);
  return triage;
}

function formatTriage(triage: TriageReport): string {
  const lines = triage.findings.flatMap((item) => [
    `[${item.checker}] ${item.id} ${item.ruleId} ${item.file}:${item.line}${item.reviewFirst ? ' (review-first)' : ''}`,
    '  ' + item.message,
    ...item.checklist.map((entry) => '  - ' + entry),
  ]);
  const summary = `${triage.findings.length} finding(s) to verify; ${triage.remembered} held back by earlier agent verdicts.`;
  const next =
    'For each, read the code and its callers, then record checker, id, status (' +
    outcomeShape.statuses.join(', ') +
    ') and evidence in outcomes.json. Save the JSON report with `loadwise agent triage --json > triage.json` and run `' +
    outcomeShape.record +
    '`.';
  // Messages and file names quote scanned code, which must not reach the terminal as control characters.
  return terminalSafe(
    [...lines, summary, ...(triage.findings.length ? [next] : []), ...formatSuggestions(triage.modelSuggestions)].join(
      '\n',
    ),
  );
}

function scopeArguments(values: { staged?: boolean; uncommitted?: boolean; 'changed-since'?: string }): string[] {
  if ([values.staged, values.uncommitted, values['changed-since'] !== undefined].filter(Boolean).length > 1)
    throw new Error('Choose one of --uncommitted, --staged, or --changed-since.');
  if (values.staged) return ['--staged'];
  if (values.uncommitted) return ['--uncommitted'];
  return values['changed-since'] === undefined ? [] : ['--changed-since', values['changed-since']];
}

// The ids an outcomes file marks false-positive; an unreadable or invalid file throws via readJson.
function falsePositiveIds(outcomesFile: string | undefined): ReadonlySet<string> | undefined {
  if (outcomesFile === undefined) return;
  const parsed = readJson(outcomesFile);
  const outcomes = isRecord(parsed) && Array.isArray(parsed.outcomes) ? parsed.outcomes : [];
  return new Set(
    outcomes.flatMap((outcome) =>
      isRecord(outcome) && outcome.status === 'false-positive' && typeof outcome.id === 'string' ? [outcome.id] : [],
    ),
  );
}

async function runAgentTriage(args: string[]): Promise<number> {
  const { values, positionals } = parseArgs({
    args,
    allowPositionals: true,
    options: {
      json: { type: 'boolean' },
      only: { type: 'string' },
      'include-review-first': { type: 'boolean' },
      staged: { type: 'boolean' },
      uncommitted: { type: 'boolean' },
      'changed-since': { type: 'string' },
      outcomes: { type: 'string' },
      help: { type: 'boolean', short: 'h' },
    },
  });
  if (values.help) {
    console.log(usage);
    return 0;
  }
  if (positionals.length > 1) throw new Error(usage);
  const includeReviewFirst = values['include-review-first'] === true;
  const checkers = selectedCheckers(values.only);
  const directory = positionals[0] ?? '.';
  const scan = await spawnChecker(
    ['check', '--json', '--include-contextual', '--only', checkers.join(','), ...scopeArguments(values), directory],
    process.cwd(),
  );
  if (!scan.stdout.trim()) throw new Error(scan.stderr.trim() || 'The scanner produced no report.');
  if (scan.stderr.trim()) console.error(terminalSafe(scan.stderr.trim()));
  const scanned = path.resolve(directory);
  const findingRoots = Object.fromEntries(
    pillars
      .filter((pillar) => checkers.includes(pillar.name))
      .map((pillar) => [pillar.name, pillar.findingRoot(scanned)]),
  );
  const triage = buildTriage(parseEngineJson(scan.stdout, 'agent triage'), {
    checkers,
    includeReviewFirst,
    fileBase: process.cwd(),
    findingRoots,
    falsePositiveIds: falsePositiveIds(values.outcomes),
  });
  console.log(values.json ? JSON.stringify(triage, null, 2) : formatTriage(triage));
  if (triage.incompleteCheckers.length) console.error('Incomplete checkers: ' + triage.incompleteCheckers.join(', '));
  return triage.incompleteCheckers.length ? 2 : 0;
}

function runAgentForget(args: string[]): number {
  const { values, positionals } = parseArgs({
    args,
    allowPositionals: true,
    options: { rule: { type: 'string' }, file: { type: 'string' }, help: { type: 'boolean', short: 'h' } },
  });
  if (values.help) {
    console.log(usage);
    return 0;
  }
  if (positionals.length) throw new Error(usage);
  const forgotten = forgetReviewOutcomes(process.cwd(), { rule: values.rule, file: values.file });
  console.log(JSON.stringify({ forgotten }));
  return 0;
}

export { buildTriage, formatTriage, runAgentForget, runAgentTriage };
export type { TriageItem, TriageReport };
