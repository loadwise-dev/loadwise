import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { writeFileAtomic } from './atomic-write.js';

const DEFAULT_UPDATE_URL = 'https://updates.loadwise.dev/latest.json';
const CACHE_TTL_MS = 24 * 60 * 60 * 1000;
const FETCH_TIMEOUT_MS = 1500;
const NO_UPDATE_CHECK_FLAG = '--no-update-check';
const NON_UPDATE_COMMANDS = new Set(['lsp', 'completion', 'agent', 'editor']);
const SKIP_FLAGS = new Set(['--json', '--sarif', '--quiet', '--watch', '--tui', '--help', '-h', '--version', '-v']);
const CI_ENV_VARS = [
  'CI',
  'GITHUB_ACTIONS',
  'GITLAB_CI',
  'CIRCLECI',
  'TRAVIS',
  'BUILDKITE',
  'TF_BUILD',
  'JENKINS_URL',
  'TEAMCITY_VERSION',
  'CODEBUILD_BUILD_ID',
] as const;
const SEMVER_PATTERN = /^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$/;

interface UpdateCacheEntry {
  lastCheckedAt: number;
  latestVersion: string;
}

export interface UpdateCheckHandle {
  finish(graceMs?: number): Promise<string | undefined>;
}

export interface UpdateCheckOptions {
  currentVersion: string;
  env?: NodeJS.ProcessEnv;
  cacheFile?: string;
  url?: string;
  now?: () => number;
}

/** Strips `--no-update-check` before any `--` positional separator so it works across all commands. */
export function stripUpdateCheckFlag(argv: readonly string[]): { argv: string[]; disabled: boolean } {
  const result: string[] = [];
  let disabled = false;
  let afterSeparator = false;
  for (const arg of argv) {
    if (!afterSeparator && arg === '--') {
      afterSeparator = true;
      result.push(arg);
      continue;
    }
    if (!afterSeparator && arg === NO_UPDATE_CHECK_FLAG) {
      disabled = true;
      continue;
    }
    result.push(arg);
  }
  return { argv: result, disabled };
}

function isTruthyFlag(value: string | undefined): boolean {
  if (!value) return false;
  const normalized = value.trim().toLowerCase();
  return normalized !== '' && normalized !== '0' && normalized !== 'false';
}

function isDisabledByEnv(env: NodeJS.ProcessEnv): boolean {
  return (
    CI_ENV_VARS.some((name) => isTruthyFlag(env[name])) ||
    isTruthyFlag(env.DO_NOT_TRACK) ||
    isTruthyFlag(env.LOADWISE_NO_UPDATE_CHECK)
  );
}

function hasDisqualifyingArgs(argv: readonly string[]): boolean {
  const first = argv[0] === '--report-crashes' ? argv[1] : argv[0];
  if (first && NON_UPDATE_COMMANDS.has(first)) return true;
  for (let index = 0; index < argv.length; index++) {
    const arg = argv[index];
    if (arg === '--') break;
    if (SKIP_FLAGS.has(arg)) return true;
    if (arg === '--format') {
      const value = argv[index + 1];
      if (value !== undefined && value !== 'text') return true;
      index++;
      continue;
    }
    if (arg.startsWith('--format=') && arg.slice('--format='.length) !== 'text') return true;
  }
  return false;
}

/** Returns true only for interactive stderr TTY invocations without CI, DO_NOT_TRACK, or opt-out flags. */
export function shouldCheckForUpdate(
  argv: readonly string[],
  env: NodeJS.ProcessEnv,
  isInteractiveTTY: boolean,
  disabledByFlag: boolean,
): boolean {
  if (!isInteractiveTTY || disabledByFlag || isDisabledByEnv(env)) return false;
  return !hasDisqualifyingArgs(argv);
}

/** Compares two semver strings (`major.minor.patch`, ignoring pre-release upgrades for stable users). */
export function isNewerVersion(latest: string, current: string): boolean {
  const latestMatch = SEMVER_PATTERN.exec(latest.trim());
  const currentMatch = SEMVER_PATTERN.exec(current.trim());
  if (!latestMatch || !currentMatch) return false;
  if (latestMatch[4] && !currentMatch[4]) return false;
  for (let part = 1; part <= 3; part++) {
    const a = Number(latestMatch[part]);
    const b = Number(currentMatch[part]);
    if (a !== b) return a > b;
  }
  return Boolean(!latestMatch[4] && currentMatch[4]);
}

function resolveCacheFile(env: NodeJS.ProcessEnv): string | undefined {
  const override = env.LOADWISE_UPDATE_CHECK_CACHE?.trim();
  if (override) return override;
  const home = os.homedir();
  const base =
    process.platform === 'win32'
      ? env.LOCALAPPDATA
      : process.platform === 'darwin'
        ? home
          ? path.join(home, 'Library', 'Caches')
          : undefined
        : env.XDG_CACHE_HOME || (home ? path.join(home, '.cache') : undefined);
  return base ? path.join(base, 'loadwise', 'update-check.json') : undefined;
}

function readCachedVersion(cacheFile: string | undefined, nowMs: number): string | undefined {
  if (!cacheFile) return undefined;
  try {
    const raw: unknown = JSON.parse(fs.readFileSync(cacheFile, 'utf8'));
    if (
      typeof raw === 'object' &&
      raw !== null &&
      'lastCheckedAt' in raw &&
      'latestVersion' in raw &&
      typeof raw.lastCheckedAt === 'number' &&
      typeof raw.latestVersion === 'string' &&
      nowMs >= raw.lastCheckedAt &&
      nowMs - raw.lastCheckedAt < CACHE_TTL_MS
    ) {
      return raw.latestVersion;
    }
  } catch {
    // Missing or unreadable cache is ignored and refreshed on the next check.
  }
  return undefined;
}

function writeCachedVersion(cacheFile: string | undefined, entry: UpdateCacheEntry): void {
  if (!cacheFile) return;
  try {
    fs.mkdirSync(path.dirname(cacheFile), { recursive: true });
    writeFileAtomic(cacheFile, JSON.stringify(entry) + '\n');
  } catch {
    // Cache writes are best-effort and must never fail a CLI command.
  }
}

function formatNotice(currentVersion: string, latestVersion: string): string {
  return `Update available: ${currentVersion} → ${latestVersion}  (run: npm i -g loadwise)`;
}

/** Starts a non-blocking, 24h-cached version check that sends no code, paths, or commands. */
export function startUpdateCheck(options: UpdateCheckOptions): UpdateCheckHandle {
  const env = options.env ?? process.env;
  const now = options.now ?? Date.now;
  const cacheFile = options.cacheFile ?? resolveCacheFile(env);
  const url = options.url ?? (env.LOADWISE_UPDATE_CHECK_URL?.trim() || DEFAULT_UPDATE_URL);
  const nowMs = now();

  const cached = readCachedVersion(cacheFile, nowMs);
  if (cached !== undefined) {
    const notice = isNewerVersion(cached, options.currentVersion)
      ? formatNotice(options.currentVersion, cached)
      : undefined;
    return { finish: () => Promise.resolve(notice) };
  }

  const controller = new AbortController();
  const requestTimeout = setTimeout(() => controller.abort(), FETCH_TIMEOUT_MS);
  requestTimeout.unref?.();

  let settled = false;
  let result: string | undefined;

  const pending = (async (): Promise<string | undefined> => {
    try {
      const response = await fetch(url, {
        method: 'GET',
        headers: { accept: 'application/json' },
        signal: controller.signal,
      });
      if (!response.ok) return undefined;
      const payload: unknown = await response.json();
      if (typeof payload !== 'object' || payload === null || !('version' in payload)) return undefined;
      if (typeof payload.version !== 'string') return undefined;
      const latestVersion = payload.version.trim();
      if (!SEMVER_PATTERN.test(latestVersion)) return undefined;
      writeCachedVersion(cacheFile, { lastCheckedAt: nowMs, latestVersion });
      result = isNewerVersion(latestVersion, options.currentVersion)
        ? formatNotice(options.currentVersion, latestVersion)
        : undefined;
      return result;
    } catch {
      return undefined;
    } finally {
      settled = true;
      clearTimeout(requestTimeout);
    }
  })();

  return {
    async finish(graceMs = 0): Promise<string | undefined> {
      if (settled) return result;
      if (graceMs <= 0) {
        controller.abort();
        return undefined;
      }
      let graceTimer: ReturnType<typeof setTimeout> | undefined;
      const expired = new Promise<undefined>((resolve) => {
        graceTimer = setTimeout(() => {
          controller.abort();
          resolve(undefined);
        }, graceMs);
        graceTimer.unref?.();
      });
      try {
        return await Promise.race([pending, expired]);
      } finally {
        if (graceTimer) clearTimeout(graceTimer);
      }
    },
  };
}
