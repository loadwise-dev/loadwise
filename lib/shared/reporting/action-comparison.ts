import fs from 'node:fs';
import path from 'node:path';
import { loadSettings } from '../config.js';
import { selectPillars } from './pillars.js';
import { mergeBaseSince } from '../../performance/migrations/enforce.js';
import { isRecord } from '../system/is-record.js';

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
const nonFastForwardWarning = "Warning: the push's earlier commit is outside HEAD's history; running a full scan.";

type RequiredBase = 'base-sha override' | 'pull request base commit';
type ResolveBase = (base: string, directory: string) => string;

function changedOnlyComparison(
  directory: string,
  env: NodeJS.ProcessEnv,
  resolveBase: ResolveBase,
): { base: string } | { warning: string; requiredBase?: RequiredBase } {
  const { GITHUB_EVENT_NAME, LOADWISE_BASE_SHA } = env;
  const pullRequestEvent = GITHUB_EVENT_NAME === 'pull_request' || GITHUB_EVENT_NAME === 'pull_request_target';
  // The comparison is required by the selected event or input even if its commit cannot be read.
  const requiredBase: RequiredBase | undefined = LOADWISE_BASE_SHA
    ? 'base-sha override'
    : pullRequestEvent
      ? 'pull request base commit'
      : undefined;
  const unavailable = { warning: unavailableBaseWarning, requiredBase };
  const base = LOADWISE_BASE_SHA || eventBase(env, pullRequestEvent);
  if (typeof base !== 'string' || !/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/i.test(base) || /^0+$/.test(base))
    return unavailable;
  try {
    const commonAncestor = resolveBase(base, directory);
    // Changed-since compares against the common ancestor, which can omit reintroduced files on a force push.
    if (commonAncestor && GITHUB_EVENT_NAME === 'push' && !LOADWISE_BASE_SHA && commonAncestor !== base.toLowerCase())
      return { warning: nonFastForwardWarning };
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

export function comparisonArgs(
  directory: string,
  env: NodeJS.ProcessEnv,
  logger: Pick<Console, 'warn' | 'error'> = console,
  resolveBase: ResolveBase = (base, cwd) => mergeBaseSince(base, cwd).base,
): { flags: string[]; incomplete: boolean } {
  if (env.LOADWISE_CHANGED_ONLY !== 'true') return { flags: [], incomplete: false };
  const comparison = changedOnlyComparison(directory, env, resolveBase);
  if ('base' in comparison) return { flags: ['--changed-since', comparison.base], incomplete: false };
  logger.warn(comparison.warning);
  const contractGate = env.LOADWISE_FAIL_ON === 'contract';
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
