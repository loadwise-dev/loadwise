// Opt-in Sentry crash reporting sends diagnostic metadata about Loadwise itself.
import crypto from 'node:crypto';
import { errorCode, errorMessage } from './error-code.js';
import { terminalSafe } from './terminal-safe.js';
import { isIP } from 'node:net';
import { fileURLToPath } from 'node:url';
import { packageManifest, packageRoot } from '../package-root.js';
import { normalizeSlashes } from './posix-path.js';

const SEND_TIMEOUT_MS = 3_000;
const DEFAULT_SENTRY_HOST = 'o4512506230603776.ingest.de.sentry.io';
const DEFAULT_SENTRY_PROJECT_ID = '4512506234273872';
// Public write-only client ingest key for loadwise-cli (EU); rate-limited via Sentry Spike Protection.
const DEFAULT_SENTRY_CLIENT_ID = '0230b9fb3fe7211d2f647690dd92f6c2';
const STACK_LOC_RE = /^(.*):(\d+):(\d+)$/;
const NORMALIZED_PACKAGE_ROOT = `${normalizeSlashes(packageRoot).replace(/\/$/, '')}/`;
const PACKAGE_FRAME_RE = /^(?:dist|lib|bin)\/(?:[\w-]+\/)*[\w.-]+\.[cm]?[jt]s$/;
const BUILT_IN_ERROR_NAMES = new Set([
  'AggregateError',
  'EvalError',
  'RangeError',
  'ReferenceError',
  'SyntaxError',
  'TypeError',
  'URIError',
]);
export const EXPECTED_CLI_ERROR_RE =
  /^(?:Usage:|Unknown (?:option|.*rule|--)|Choose (?:either |one of )|Option '[^']+' argument|Pass one checker name|Expected (?:an existing|a project directory|a project-relative path|a nonempty)|--[a-z][a-z-]* (?:must be|is only valid|cannot be combined|supports|accepts|is read-only|apply to)|Invalid |Cannot (?:combine|load) |Cannot find (?:tsconfig|jsconfig|config|project|file|directory)\b|No (?:tsconfig|inputs were found|supported source files|package-lock\.json|such project directory:)|Baseline not found:|ENOENT:|error TS\d+:|Option '[^']+' must be|Unsupported |.* must be an array\.|check never changes (?:source )?files\.|--uncommitted requires a Git repository|fix accepts at most one project directory\.|Project directory ".*" (?:does not exist|is not a directory)\.|Workspace packages are missing|Trace file contains invalid JSON|The Sublime package link at .* has a missing target.|Initialize local review history|The (?:Performance|Reliability|Maintainability|Security|Accessibility) scan did not complete|.*\.findings contains a finding|(?:--(?:staged|changed-since) could not read git changes: )?(?:Git (?:refuses to|cannot) read this repository|Git cannot find the commit or branch |the current branch has no commit yet\.))/;

interface ParsedDsn {
  envelopeUrl: string;
  authHeader: string;
}

interface StackFrame {
  filename: string;
  abs_path: string;
  in_app: true;
  lineno: number;
  colno: number;
}

/**
 * Parses a Sentry DSN into its Envelope endpoint URL and X-Sentry-Auth header.
 * Returns null when the DSN is empty or malformed.
 */
function parseSentryDsn(dsn: string): ParsedDsn | null {
  const trimmed = dsn.trim();
  if (!trimmed) return null;
  let url: URL;
  try {
    url = new URL(trimmed);
  } catch {
    return null;
  }
  const { hostname, protocol } = url;
  const loopback =
    hostname === 'localhost' || hostname === '[::1]' || (isIP(hostname) === 4 && hostname.startsWith('127.'));
  if ((protocol !== 'https:' && !(protocol === 'http:' && loopback)) || !url.username || !hostname) return null;
  const segments = url.pathname.split('/').filter(Boolean);
  const projectId = segments.pop();
  if (!projectId || !/^\d+$/.test(projectId)) return null;
  const prefix = segments.length > 0 ? `/${segments.join('/')}` : '';
  return {
    envelopeUrl: `${url.protocol}//${url.host}${prefix}/api/${projectId}/envelope/`,
    authHeader: `Sentry sentry_version=7, sentry_client=loadwise/${packageManifest.version}, sentry_key=${url.username}`,
  };
}

class CliUsageError extends Error {
  constructor(message: string, options?: ErrorOptions) {
    super(message, options);
    this.name = 'CliUsageError';
  }
}

/**
 * Returns true for expected CLI usage, flag, or input validation errors that should not page Sentry.
 */
function isExpectedCliError(error: unknown): boolean {
  if (error instanceof CliUsageError) return true;
  if (errorCode(error) === 'ERR_PARSE_ARGS_INVALID_OPTION_VALUE') return true;
  const message = describeCrash(error);
  // Without a word from Git the question itself failed: Git was stopped or answered too much.
  if (message.startsWith("Could not inspect the repository's git filters.")) return /\b(?:fatal|error): /.test(message);
  return EXPECTED_CLI_ERROR_RE.test(message.trim());
}

function normalizeLocationPath(raw: string): string {
  let candidate = raw.trim();
  if (candidate.startsWith('file://')) {
    try {
      candidate = fileURLToPath(candidate);
    } catch {
      return candidate;
    }
  }
  return normalizeSlashes(candidate);
}

function parseFrame(line: string): StackFrame | null {
  const trimmed = line.trim();
  if (!trimmed.startsWith('at ')) return null;
  const body = trimmed.slice(3);
  const parenIndex = body.indexOf(' (');
  const rawLocation = parenIndex === -1 ? body : body.slice(parenIndex + 2, body.endsWith(')') ? -1 : undefined);
  const locMatch = STACK_LOC_RE.exec(rawLocation);
  if (!locMatch) return null;

  const normalized = normalizeLocationPath(locMatch[1]);
  const rootMatch =
    process.platform === 'win32'
      ? normalized.toLowerCase().startsWith(NORMALIZED_PACKAGE_ROOT.toLowerCase())
      : normalized.startsWith(NORMALIZED_PACKAGE_ROOT);
  if (!rootMatch) return null;
  const relative = normalized.slice(NORMALIZED_PACKAGE_ROOT.length);
  if (!PACKAGE_FRAME_RE.test(relative)) return null;
  return {
    filename: relative,
    abs_path: 'app:///' + relative,
    in_app: true,
    lineno: Number(locMatch[2]),
    colno: Number(locMatch[3]),
  };
}

/**
 * Keeps only package-relative Loadwise locations and drops arbitrary stack labels.
 */
function sanitizeStack(stack: string | undefined): StackFrame[] {
  if (!stack) return [];
  const frames: StackFrame[] = [];
  for (const line of stack.split(/\r?\n/)) {
    const frame = parseFrame(line);
    if (frame) frames.push(frame);
  }
  // Sentry expects stack frames ordered oldest-to-newest.
  return frames.reverse();
}

/**
 * Builds a 3-line Sentry Envelope without free-form exception data.
 */
function buildEnvelope(
  error: unknown,
  command: string,
  version: string,
  options: { environment?: string; eventId?: string } = {},
): string {
  const eventId = options.eventId ?? crypto.randomUUID().replaceAll('-', '');
  const sentAt = new Date().toISOString();
  const errorName = error instanceof Error ? error.name : 'Error';
  const type = BUILT_IN_ERROR_NAMES.has(errorName) ? errorName : 'Error';
  const frames = error instanceof Error ? sanitizeStack(error.stack) : [];

  const header = JSON.stringify({ event_id: eventId, sent_at: sentAt });
  const itemHeader = JSON.stringify({ type: 'event' });
  const payload = JSON.stringify({
    event_id: eventId,
    timestamp: sentAt,
    platform: 'node',
    level: 'error',
    release: `loadwise@${version}`,
    environment: options.environment ?? (process.env.CI ? 'ci' : 'local'),
    tags: {
      command: command || 'check',
      node: process.version,
      platform: process.platform,
    },
    exception: {
      values: [
        {
          type,
          value: 'Unexpected Loadwise error',
          ...(frames.length > 0 ? { stacktrace: { frames } } : {}),
        },
      ],
    },
  });

  return `${header}\n${itemHeader}\n${payload}\n`;
}

function resolveCrashReportTarget(options: { flagEnabled?: boolean; env?: NodeJS.ProcessEnv } = {}): ParsedDsn | null {
  const env = options.env ?? process.env;
  if (!options.env && env.NODE_TEST_CONTEXT) return null;
  if (env.LOADWISE_SENTRY_DSN) return parseSentryDsn(env.LOADWISE_SENTRY_DSN);
  const envEnabled = env.LOADWISE_CRASH_REPORTS === '1' || env.LOADWISE_CRASH_REPORTS === 'true';
  if (!options.flagEnabled && !envEnabled) return null;
  return {
    envelopeUrl: `https://${DEFAULT_SENTRY_HOST}/api/${DEFAULT_SENTRY_PROJECT_ID}/envelope/`,
    authHeader: `Sentry sentry_version=7, sentry_client=loadwise/${packageManifest.version}, sentry_key=${DEFAULT_SENTRY_CLIENT_ID}`,
  };
}

/**
 * Sends a sanitized crash envelope when crash reporting is enabled. Never throws or blocks exit.
 */
async function reportCrash(
  error: unknown,
  command: string,
  dsnOrTarget: string | ParsedDsn | undefined = resolveCrashReportTarget() ?? undefined,
): Promise<boolean> {
  if (!dsnOrTarget) return false;
  const parsed = typeof dsnOrTarget === 'string' ? parseSentryDsn(dsnOrTarget) : dsnOrTarget;
  if (!parsed) return false;
  try {
    const body = buildEnvelope(error, command, packageManifest.version);
    const response = await fetch(parsed.envelopeUrl, {
      method: 'POST',
      redirect: 'error',
      headers: {
        'Content-Type': 'application/x-sentry-envelope',
        'X-Sentry-Auth': parsed.authHeader,
      },
      body,
      signal: AbortSignal.timeout(SEND_TIMEOUT_MS),
    });
    return response.ok;
  } catch {
    return false;
  }
}

/** Formats a thrown value for stderr; unprintable values (e.g. Object.create(null)) must not stop the exit-2 path. */
export function describeCrash(error: unknown): string {
  try {
    return terminalSafe(errorMessage(error));
  } catch {
    return 'unprintable error value';
  }
}

/**
 * Installs uncaughtException / unhandledRejection listeners when crash reporting is enabled.
 */
function installGlobalCrashHandlers(command: string, target: ParsedDsn | null = resolveCrashReportTarget()): void {
  if (!target) return;
  let handling = false;
  const handleCrash = (error: unknown) => {
    if (handling) return;
    handling = true;
    console.error('Unexpected Loadwise error: ' + describeCrash(error));
    void reportCrash(error, command, target).finally(() => process.exit(2));
  };
  process.on('uncaughtException', handleCrash);
  process.on('unhandledRejection', handleCrash);
}

export {
  CliUsageError,
  parseSentryDsn,
  resolveCrashReportTarget,
  buildEnvelope,
  reportCrash,
  isExpectedCliError,
  installGlobalCrashHandlers,
};
