import fs from 'node:fs';
import path from 'node:path';
import { loadSettings } from '../config.js';
import { selectPillars } from './pillars.js';
import { mergeBaseSince } from '../../performance/migrations/enforce.js';
import { isRecord } from '../system/is-record.js';
import { runGit } from '../system/git.js';
import type { Finding } from '../types.js';
import type { ReportEntry } from '../types/report-formats.js';

function eventBase(env: NodeJS.ProcessEnv, pullRequestEvent: boolean): unknown {
  const { GITHUB_EVENT_NAME, GITHUB_EVENT_PATH } = env;
  if (!GITHUB_EVENT_PATH) return;
  let payload: unknown;
  try {
    payload = JSON.parse(fs.readFileSync(GITHUB_EVENT_PATH, 'utf8'));
  } catch {
    return;
  }
  if (!isRecord(payload)) return;
  if (GITHUB_EVENT_NAME === 'push') return payload.before;
  if (GITHUB_EVENT_NAME === 'merge_group' && isRecord(payload.merge_group)) return payload.merge_group.base_sha;
  if (pullRequestEvent && isRecord(payload.pull_request) && isRecord(payload.pull_request.base))
    return payload.pull_request.base.sha;
}

const unavailableBaseWarning =
  'Warning: changed-only has no usable base commit; running a full scan. Fetch the base and full history with actions/checkout fetch-depth: 0.';
const shallowCheckoutWarning =
  'Warning: this checkout is shallow, so the base commit is unavailable; running a full scan that gates on every finding, not only the changed lines. Set fetch-depth: 0 on actions/checkout to gate on new code.';
const baseCheckoutWarning =
  'Warning: the checkout holds the pull request base, not its changes (pull_request_target checks out the base branch by default), so there is nothing to compare; running a full scan that gates on every finding. Run Loadwise in a pull_request workflow to gate on new code; never check out or install pull request code under pull_request_target.';
const nonFastForwardWarning = "Warning: the push's earlier commit is outside HEAD's history; running a full scan.";

type RequiredBase = 'base-sha override' | 'pull request base commit';
type ResolveBase = (base: string, directory: string) => string;
type IsShallow = (directory: string) => boolean;
/** Whether the checkout is the pull request's base rather than its changes, so a diff against the base is empty. */
type HoldsBase = (base: string, directory: string, env: NodeJS.ProcessEnv) => boolean;

interface ChangedScope {
  enabled: boolean;
  /** Chosen by default for a pull request rather than requested, so an unusable base must not fail the run. */
  implicit: boolean;
}

function isPullRequestEvent(env: NodeJS.ProcessEnv): boolean {
  return env.GITHUB_EVENT_NAME === 'pull_request' || env.GITHUB_EVENT_NAME === 'pull_request_target';
}

// `scope` wins; the older `changed-only` input still works. With neither set, pull requests gate on new code.
function changedScope(env: NodeJS.ProcessEnv): ChangedScope {
  const { LOADWISE_SCOPE, LOADWISE_CHANGED_ONLY } = env;
  if (LOADWISE_SCOPE === 'changed') return { enabled: true, implicit: false };
  if (LOADWISE_SCOPE === 'all') return { enabled: false, implicit: false };
  if (LOADWISE_CHANGED_ONLY === 'true') return { enabled: true, implicit: false };
  if (LOADWISE_CHANGED_ONLY === 'false') return { enabled: false, implicit: false };
  return { enabled: isPullRequestEvent(env), implicit: true };
}

function defaultIsShallow(directory: string): boolean {
  const result = runGit(directory, ['rev-parse', '--is-shallow-repository'], { useCwd: true });
  return result.ok && result.stdout.trim() === 'true';
}

function payloadChangedFiles(env: NodeJS.ProcessEnv): number {
  const { GITHUB_EVENT_PATH } = env;
  if (!GITHUB_EVENT_PATH) return 0;
  try {
    const payload: unknown = JSON.parse(fs.readFileSync(GITHUB_EVENT_PATH, 'utf8'));
    const changed = isRecord(payload) && isRecord(payload.pull_request) ? payload.pull_request.changed_files : 0;
    return typeof changed === 'number' ? changed : 0;
  } catch {
    return 0;
  }
}

// pull_request_target checks out the base branch by default: HEAD is the base, or nothing differs from it although
// the pull request changed files. Either way an empty diff would pass the gate without looking at the change.
function defaultHoldsBase(base: string, directory: string, env: NodeJS.ProcessEnv): boolean {
  const head = runGit(directory, ['rev-parse', 'HEAD'], { useCwd: true });
  if (head.ok && head.stdout.trim().toLowerCase() === base.toLowerCase()) return true;
  if (payloadChangedFiles(env) <= 0) return false;
  return runGit(directory, ['diff', '--quiet', '--end-of-options', base, 'HEAD'], { useCwd: true }).status === 0;
}

function isCommitSha(value: unknown): value is string {
  return typeof value === 'string' && /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/i.test(value) && !/^0+$/.test(value);
}

function changedOnlyComparison(
  directory: string,
  env: NodeJS.ProcessEnv,
  resolveBase: ResolveBase,
  isShallow: IsShallow,
  holdsBase: HoldsBase,
): { base: string } | { warning: string; requiredBase?: RequiredBase } {
  const { GITHUB_EVENT_NAME, LOADWISE_BASE_SHA } = env;
  const pullRequestEvent = isPullRequestEvent(env);
  // The comparison is required by the selected event or input even if its commit cannot be read.
  const requiredBase: RequiredBase | undefined = LOADWISE_BASE_SHA
    ? 'base-sha override'
    : pullRequestEvent
      ? 'pull request base commit'
      : undefined;
  const unavailable = {
    warning: isShallow(directory) ? shallowCheckoutWarning : unavailableBaseWarning,
    requiredBase,
  };
  const pullRequestBase = eventBase(env, pullRequestEvent);
  const base = LOADWISE_BASE_SHA || pullRequestBase;
  if (!isCommitSha(base)) return unavailable;
  try {
    const commonAncestor = resolveBase(base, directory);
    // Changed-since compares against the common ancestor, which can omit reintroduced files on a force push.
    if (commonAncestor && GITHUB_EVENT_NAME === 'push' && !LOADWISE_BASE_SHA && commonAncestor !== base.toLowerCase())
      return { warning: nonFastForwardWarning };
    // An explicit base-sha does not make the checkout hold the changes, so test the pull request's own base when known.
    const checkoutBase = isCommitSha(pullRequestBase) ? pullRequestBase : base;
    if (commonAncestor && pullRequestEvent && holdsBase(checkoutBase, directory, env))
      return { warning: baseCheckoutWarning, requiredBase };
    if (commonAncestor) return { base };
  } catch {
    // Checkouts with incomplete history still run the check in full.
  }
  return unavailable;
}

function includesReliability(directory: string, env: NodeJS.ProcessEnv): boolean {
  const { LOADWISE_CHECKERS, LOADWISE_SKIP, LOADWISE_CONFIG } = env;
  const explicit = LOADWISE_CONFIG ? path.resolve(directory, LOADWISE_CONFIG) : undefined;
  const selection =
    LOADWISE_CHECKERS || LOADWISE_SKIP
      ? { only: LOADWISE_CHECKERS || undefined, skip: LOADWISE_SKIP || undefined }
      : { only: loadSettings({ directory, explicit, configFlag: '--config' }).checkers?.join(',') };
  return selectPillars(selection).some(({ name }) => name === 'rel');
}

interface ComparisonOptions {
  logger?: Pick<Console, 'warn' | 'error'>;
  resolveBase?: ResolveBase;
  isShallow?: IsShallow;
  holdsBase?: HoldsBase;
}

export function comparisonArgs(
  directory: string,
  env: NodeJS.ProcessEnv,
  {
    logger = console,
    resolveBase = (base, cwd) => mergeBaseSince(base, cwd).base,
    isShallow = defaultIsShallow,
    holdsBase = defaultHoldsBase,
  }: ComparisonOptions = {},
): { flags: string[]; incomplete: boolean } {
  const scope = changedScope(env);
  if (!scope.enabled) return { flags: [], incomplete: false };
  const comparison = changedOnlyComparison(directory, env, resolveBase, isShallow, holdsBase);
  if ('base' in comparison) return { flags: ['--changed-since', comparison.base], incomplete: false };
  logger.warn(comparison.warning);
  const contractGate = env.LOADWISE_FAIL_ON === 'contract';
  // A default the user never asked for falls back to a full, loudly warned scan instead of an incomplete one. An
  // explicit base-sha or a contract gate is a request for the comparison, so losing it must still fail the run.
  if (scope.implicit && !contractGate && !env.LOADWISE_BASE_SHA) return { flags: [], incomplete: false };
  const incomplete = (contractGate || comparison.requiredBase !== undefined) && includesReliability(directory, env);
  if (incomplete) {
    logger.error(
      contractGate
        ? 'Cannot compare API contracts without a usable base commit. The contract-gated scan is incomplete.'
        : `Cannot compare API contracts without a usable ${comparison.requiredBase}. The changed-only scan is incomplete.`,
    );
  }
  return { flags: [], incomplete };
}

type ReportEntries = readonly ReportEntry[];

function findingIdentity(pillar: string, finding: Finding): string {
  return JSON.stringify([pillar, finding.ruleId, finding.file, finding.line, finding.column, finding.message]);
}

/**
 * Counts the full scan's findings that the changed-lines scan did not report. Findings are matched by identity, not
 * subtracted as totals, because the changed scan also reports comparisons (such as removed API operations) that a
 * full scan without a base never produces.
 */
export function omittedFindingCount(gated: ReportEntries, full: ReportEntries): number {
  const unmatched = new Map<string, number>();
  for (const { pillar, report } of gated)
    for (const finding of report?.findings ?? []) {
      const identity = findingIdentity(pillar, finding);
      unmatched.set(identity, (unmatched.get(identity) ?? 0) + 1);
    }
  let omitted = 0;
  for (const { pillar, report } of full)
    for (const finding of report?.findings ?? []) {
      const identity = findingIdentity(pillar, finding);
      const remaining = unmatched.get(identity) ?? 0;
      if (remaining > 0) unmatched.set(identity, remaining - 1);
      else omitted++;
    }
  return omitted;
}
