// Pure comparison logic of the Go-engine parity harness (scripts/go-parity.ts). Findings are compared as whole
// payloads in order: JSON.stringify keeps key order, so equal text means equal payload in equal key order.

import { compareText } from '../lib/shared/system/compare-text.js';

type Json = Record<string, unknown>;

/** The parts of a `--json` report the comparison reads. */
interface ParityReport {
  findings: Json[];
  scannedFiles?: unknown;
  skippedFiles?: unknown;
  coverage?: unknown;
}

/** One program job's trace file: the engine's outcome before the Node tail, and the fix plans keyed by finding. */
interface TraceJob {
  outcome: { findings: Json[] };
  plans: Array<[number, unknown]>;
}

/** Trace files of one engine run by program job index. */
type TraceSet = ReadonlyMap<number, TraceJob>;

type DifferenceKind = 'missing' | 'extra' | 'payload' | 'order';

interface Example {
  kind: DifferenceKind;
  where: string;
  detail: string;
}

interface Difference {
  jsCount: number;
  goCount: number;
  missing: number;
  extra: number;
  payload: number;
  order: number;
  examples: Example[];
}

interface RuleComparison {
  ruleId: string;
  report: Difference;
  outcome: Difference;
  /** The most findings either engine has for the rule in either layer; 0 means there is nothing to compare. */
  evidence: number;
  passed: boolean;
}

interface RunComparison {
  stdoutEqual: boolean;
  stderrOnlyJs: string[];
  stderrOnlyGo: string[];
  exitEqual: boolean;
  scannedFilesEqual: boolean;
  skippedFilesEqual: boolean;
  coverageEqual: boolean;
}

const MAX_EXAMPLES_PER_RULE = 5;
const MAX_DETAIL_LENGTH = 160;

/** A finding as one comparable item: the whole payload text and where it is reported. */
interface Item {
  text: string;
  location: string;
  value: Json;
}

const itemOf = (value: Json, plans?: unknown): Item => ({
  text: JSON.stringify(value) + (plans === undefined ? '' : `\u0000plans:${JSON.stringify(plans)}`),
  location: `${String(value.file)}:${String(value.line)}:${String(value.column)}`,
  value,
});

const clip = (text: string): string =>
  text.length > MAX_DETAIL_LENGTH ? `${text.slice(0, MAX_DETAIL_LENGTH)}...` : text;

/** Top-level keys whose values differ, or `key order` when only the order of the keys differs. */
function differingKeys(js: Json, go: Json): string {
  const keys = [...new Set([...Object.keys(js), ...Object.keys(go)])];
  const different = keys.filter((key) => JSON.stringify(js[key]) !== JSON.stringify(go[key]));
  if (different.length > 0) return different.sort(compareText).join(', ');
  return Object.keys(js).join() === Object.keys(go).join() ? 'plans' : 'key order';
}

function countTexts(items: readonly Item[]): Map<string, number> {
  const counts = new Map<string, number>();
  for (const item of items) counts.set(item.text, (counts.get(item.text) ?? 0) + 1);
  return counts;
}

/** Items of `items` whose text is not matched by one of `other`, keeping each text's surplus count. */
function surplus(items: readonly Item[], other: readonly Item[]): Item[] {
  const available = countTexts(other);
  return items.filter((item) => {
    const left = available.get(item.text) ?? 0;
    if (left > 0) available.set(item.text, left - 1);
    return left === 0;
  });
}

/** Compares two ordered lists of findings of one rule and classifies every difference. */
function compareItems(jsItems: readonly Item[], goItems: readonly Item[]): Difference {
  const result: Difference = {
    jsCount: jsItems.length,
    goCount: goItems.length,
    missing: 0,
    extra: 0,
    payload: 0,
    order: 0,
    examples: [],
  };
  const note = (example: Example): void => {
    if (result.examples.length < MAX_EXAMPLES_PER_RULE) result.examples.push(example);
  };
  const onlyJs = surplus(jsItems, goItems);
  const onlyGo = surplus(goItems, jsItems);
  const unpairedGo = [...onlyGo];
  for (const item of onlyJs) {
    const partner = unpairedGo.findIndex((candidate) => candidate.location === item.location);
    if (partner === -1) {
      result.missing++;
      note({ kind: 'missing', where: item.location, detail: clip(item.text) });
      continue;
    }
    const [paired] = unpairedGo.splice(partner, 1);
    result.payload++;
    note({ kind: 'payload', where: item.location, detail: `differs in ${differingKeys(item.value, paired.value)}` });
  }
  for (const item of unpairedGo) {
    result.extra++;
    note({ kind: 'extra', where: item.location, detail: clip(item.text) });
  }
  if (onlyJs.length === 0 && onlyGo.length === 0) {
    jsItems.forEach((item, index) => {
      if (item.text === goItems[index]?.text) return;
      result.order++;
      note({
        kind: 'order',
        where: item.location,
        detail: `position ${index} holds ${goItems[index]?.location ?? 'nothing'}`,
      });
    });
  }
  return result;
}

const isEmpty = (difference: Difference): boolean =>
  difference.missing + difference.extra + difference.payload + difference.order === 0;

/** Layer 1: the findings of `ruleId` in the final reports, in report order. */
function compareReportLayer(js: ParityReport, go: ParityReport, ruleId: string): Difference {
  const items = (report: ParityReport): Item[] =>
    report.findings.filter((finding) => finding.ruleId === ruleId).map((finding) => itemOf(finding));
  return compareItems(items(js), items(go));
}

/**
 * Layer 2: per program job (matched by job index) the findings of `ruleId` in the outcome with the fix plans attached
 * to them. Jobs are joined in index order, so a job that exists in one engine only shows up as missing or extra.
 */
function compareOutcomeLayer(js: TraceSet, go: TraceSet, ruleId: string): Difference {
  const items = (trace: TraceSet, index: number): Item[] => {
    const job = trace.get(index);
    if (!job) return [];
    const plansByFinding = new Map(job.plans);
    return job.outcome.findings.flatMap((finding, position) =>
      finding.ruleId === ruleId ? [itemOf(finding, plansByFinding.get(position))] : [],
    );
  };
  const indexes = [...new Set([...js.keys(), ...go.keys()])].sort((left, right) => left - right);
  const total: Difference = { jsCount: 0, goCount: 0, missing: 0, extra: 0, payload: 0, order: 0, examples: [] };
  for (const index of indexes) {
    const difference = compareItems(items(js, index), items(go, index));
    for (const key of ['jsCount', 'goCount', 'missing', 'extra', 'payload', 'order'] as const)
      total[key] += difference[key];
    for (const example of difference.examples) {
      if (total.examples.length < MAX_EXAMPLES_PER_RULE)
        total.examples.push({ ...example, where: `job ${index} ${example.where}` });
    }
  }
  return total;
}

/** Compares every rule of `ruleIds` on one repository and command. */
function compareRules(
  js: { report: ParityReport; trace: TraceSet },
  go: { report: ParityReport; trace: TraceSet },
  ruleIds: readonly string[],
): RuleComparison[] {
  return ruleIds.map((ruleId) => {
    const report = compareReportLayer(js.report, go.report, ruleId);
    const outcome = compareOutcomeLayer(js.trace, go.trace, ruleId);
    return {
      ruleId,
      report,
      outcome,
      evidence: Math.max(report.jsCount, report.goCount, outcome.jsCount, outcome.goCount),
      passed: isEmpty(report) && isEmpty(outcome),
    };
  });
}

/** `missing a, extra b, payload c, order d` for the non-zero counts, or an empty string. */
function describeDifference(difference: Difference): string {
  return (['missing', 'extra', 'payload', 'order'] as const)
    .filter((kind) => difference[kind] > 0)
    .map((kind) => `${kind} ${difference[kind]}`)
    .join(', ');
}

/** The cell of the matrix: `PASS n`, `- 0` when neither engine reports anything, or `FAIL ...`. */
function describeCell(comparison: RuleComparison): string {
  if (!comparison.passed) {
    return `FAIL ${[describeDifference(comparison.report), describeDifference(comparison.outcome)].filter(Boolean).join('; ')}`;
  }
  return comparison.evidence === 0 ? '- 0' : `PASS ${comparison.report.jsCount}`;
}

/**
 * A report's text without the engine it names, which is the one field that differs by design. Text that is not a JSON
 * object is compared as it is.
 */
function withoutEngineLabel(stdout: string): string {
  try {
    const report: unknown = JSON.parse(stdout);
    if (typeof report !== 'object' || report === null || Array.isArray(report)) return stdout;
    return JSON.stringify({ ...report, engine: undefined });
  } catch {
    return stdout;
  }
}

/**
 * The layer 3 comparison of two whole runs; `stderr` is compared line by line as sets with their counts, and
 * `stdout` without the engine label.
 */
function compareRuns(
  js: { stdout: string; stderr: string; exitCode: number | null; report: ParityReport },
  go: { stdout: string; stderr: string; exitCode: number | null; report: ParityReport },
): RunComparison {
  const lines = (text: string): string[] => text.split(/\r?\n/).filter((line) => line.trim() !== '');
  const jsLines = lines(js.stderr).map((line) => itemOf({ file: line }));
  const goLines = lines(go.stderr).map((line) => itemOf({ file: line }));
  const same = (left: unknown, right: unknown): boolean => JSON.stringify(left) === JSON.stringify(right);
  return {
    stdoutEqual: withoutEngineLabel(js.stdout) === withoutEngineLabel(go.stdout),
    stderrOnlyJs: surplus(jsLines, goLines).map((item) => String(item.value.file)),
    stderrOnlyGo: surplus(goLines, jsLines).map((item) => String(item.value.file)),
    exitEqual: js.exitCode === go.exitCode,
    scannedFilesEqual: same(js.report.scannedFiles, go.report.scannedFiles),
    skippedFilesEqual: same(js.report.skippedFiles, go.report.skippedFiles),
    coverageEqual: same(js.report.coverage, go.report.coverage),
  };
}

export {
  compareItems,
  compareOutcomeLayer,
  compareReportLayer,
  compareRules,
  compareRuns,
  describeCell,
  describeDifference,
  isEmpty,
};
export type {
  Difference,
  DifferenceKind,
  Example,
  Json,
  ParityReport,
  RuleComparison,
  RunComparison,
  TraceJob,
  TraceSet,
};
