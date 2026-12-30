// Pure parts of scripts/fix-bench.ts: fixture naming, the coverage ratchet, the comparison of text
// outside the applied hunks, finding comparison and known-failure accounting. No file or process access.

import { countBy, newEntries } from './count-delta.js';
import { compareText } from '../lib/shared/system/compare-text.js';

type FixtureKind = 'positive' | 'negative' | 'edge';

/** The properties every fixture is checked for; a negative fixture only gets `noEdit`. */
const PROPERTIES = [
  'parses',
  'types',
  'targetGone',
  'noNewFindings',
  'idempotent',
  'scope',
  'untouched',
  'noFinding',
  'noEdit',
] as const;
type Property = (typeof PROPERTIES)[number];

const FIXTURE_KINDS: readonly FixtureKind[] = ['positive', 'negative', 'edge'];
const FIXTURE_NAME = /^(positive|negative|edge)\.(.+?)(\.fixture)?$/;
const DOCKERFILE_EXTENSION = 'Dockerfile';

/** Fixture names are `<kind>.<extension>` plus an optional `.fixture` suffix that keeps tsc and linters off them. */
function parseFixtureName(name: string): { kind: FixtureKind; extension: string } | undefined {
  const match = FIXTURE_NAME.exec(name);
  if (!match) return undefined;
  const kind = FIXTURE_KINDS.find((candidate) => candidate === match[1]);
  return kind && { kind, extension: match[2] };
}

/** The name a fixture takes inside the temporary project; Dockerfiles are recognised by basename. */
function projectFileName(kind: FixtureKind, extension: string): string {
  return extension === DOCKERFILE_EXTENSION ? DOCKERFILE_EXTENSION : `${kind}.${extension}`;
}

type RulesByChecker = Readonly<Record<string, readonly string[]>>;

interface CoverageProblems {
  /** Fixable rules with no fixture that are not listed as exceptions. */
  missing: string[];
  /** Listed exceptions that now have fixtures, so the list must shrink. */
  stale: string[];
  /** Listed exceptions that are not fixable rules at all. */
  unknown: string[];
  /** Fixture folders of rules that are not fixable. */
  orphaned: string[];
}

const qualified = (checker: string, rule: string): string => `${checker}/${rule}`;

function flatten(rules: RulesByChecker): string[] {
  return Object.entries(rules).flatMap(([checker, ruleIds]) => ruleIds.map((rule) => qualified(checker, rule)));
}

/** The ratchet: every fixable rule has fixtures or is a listed exception, and exceptions only shrink. */
function coverageProblems(
  fixable: RulesByChecker,
  withFixtures: RulesByChecker,
  exceptions: RulesByChecker,
): CoverageProblems {
  const fixableRules = new Set(flatten(fixable));
  const covered = new Set(flatten(withFixtures));
  const excepted = new Set(flatten(exceptions));
  return {
    missing: [...fixableRules].filter((rule) => !covered.has(rule) && !excepted.has(rule)).sort(compareText),
    stale: [...excepted].filter((rule) => fixableRules.has(rule) && covered.has(rule)).sort(compareText),
    unknown: [...excepted].filter((rule) => !fixableRules.has(rule)).sort(compareText),
    orphaned: [...covered].filter((rule) => !fixableRules.has(rule)).sort(compareText),
  };
}

const hasCoverageProblems = (problems: CoverageProblems): boolean =>
  Object.values(problems).some((entries) => entries.length > 0);

/** A range of original lines a fix replaced: `line` is 1-based, `lineCount` 0 for a pure insertion. */
interface LineRange {
  line: number;
  lineCount: number;
}

/**
 * The 1-based original lines that lie outside every applied range and are not found, in order, in the fixed
 * text. Lines are split on `\n` only, so a changed line ending is a violation.
 */
function changedOutsideRegions(original: string, fixed: string, ranges: readonly LineRange[]): number[] {
  const inRange = (lineNumber: number) =>
    ranges.some(({ line, lineCount }) => lineNumber >= line && lineNumber < line + lineCount);
  const fixedLines = fixed.split('\n');
  const violations: number[] = [];
  let cursor = 0;
  original.split('\n').forEach((text, index) => {
    if (inRange(index + 1)) return;
    const found = fixedLines.indexOf(text, cursor);
    if (found === -1) violations.push(index + 1);
    else cursor = found + 1;
  });
  return violations;
}

/** A finding reduced to what stays stable when a fix moves lines: rule, file and the flagged line's text. */
interface FindingLocation {
  rule: string;
  file: string;
  text: string;
}

const normalizeText = (text: string): string => text.trim().replaceAll(/\s+/g, ' ');
const locationKey = ({ rule, file, text }: FindingLocation): string => `${rule}\0${file}\0${normalizeText(text)}`;

/** Findings present after a fix beyond how many of the same rule, file and text were present before. */
function introducedFindings(before: readonly FindingLocation[], after: readonly FindingLocation[]): string[] {
  const added = newEntries(countBy(after, locationKey), countBy(before, locationKey));
  return added.map((key) => key.split('\0').join(' | '));
}

interface KnownFailure {
  rule: string;
  fixture: string;
  property: Property;
  reason: string;
}

interface FixtureFailure {
  rule: string;
  fixture: string;
  property: Property | 'runError';
  detail: string;
}

interface FailureAccounting {
  unexpected: FixtureFailure[];
  known: FixtureFailure[];
  /** Known failures that no longer fail, so their entry must be removed. */
  stale: KnownFailure[];
}

const sameFailure = (failure: FixtureFailure | KnownFailure, known: KnownFailure): boolean =>
  failure.rule === known.rule && failure.fixture === known.fixture && failure.property === known.property;

/** Splits failures into new ones and ones recorded in known-failures.json; a recorded one that passes is stale. */
function accountFailures(
  failures: readonly FixtureFailure[],
  knownFailures: readonly KnownFailure[],
  ranFixtures: ReadonlySet<string>,
): FailureAccounting {
  const incomplete = new Set(
    failures.filter(({ property }) => property === 'runError').map(({ rule, fixture }) => `${rule}/${fixture}`),
  );
  const isKnown = (failure: FixtureFailure) =>
    failure.property !== 'runError' && knownFailures.some((known) => sameFailure(failure, known));
  return {
    unexpected: failures.filter((failure) => !isKnown(failure)),
    known: failures.filter(isKnown),
    stale: knownFailures.filter(
      (known) =>
        ranFixtures.has(`${known.rule}/${known.fixture}`) &&
        !incomplete.has(`${known.rule}/${known.fixture}`) &&
        !failures.some((failure) => sameFailure(failure, known)),
    ),
  };
}

export {
  PROPERTIES,
  parseFixtureName,
  projectFileName,
  coverageProblems,
  hasCoverageProblems,
  changedOutsideRegions,
  introducedFindings,
  accountFailures,
  qualified,
};
export type {
  FixtureKind,
  Property,
  RulesByChecker,
  CoverageProblems,
  LineRange,
  FindingLocation,
  KnownFailure,
  FixtureFailure,
  FailureAccounting,
};

// Exit 0 and 1 are completed scans (1 means findings). Any other status is incomplete or skipped input, whose
// partial JSON must not count as a clean result.
export function requireCompletedScan(status: number | null, label: string): void {
  if (status !== 0 && status !== 1) throw new Error(`${label}: exited with status ${status}; the scan is incomplete`);
}

/** Selector names that match no known checker or rule, so a typo cannot pass as an empty run. */
export function unknownSelectors(
  selectors: { checkers?: ReadonlySet<string>; rules?: ReadonlySet<string> },
  knownCheckers: readonly string[],
  knownRules: readonly string[],
): string[] {
  const unknown = (chosen: ReadonlySet<string> | undefined, known: readonly string[], kind: string) =>
    [...(chosen ?? [])].filter((name) => !known.includes(name)).map((name) => `${kind} ${name}`);
  return [...unknown(selectors.checkers, knownCheckers, 'checker'), ...unknown(selectors.rules, knownRules, 'rule')];
}
