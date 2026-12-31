// Looks up pinned versions through the OSV API. Only package identities and versions leave the machine.
// Answers are cached for a day so a repeated run makes no
// requests.
import fs from 'node:fs';
import { createHash } from 'node:crypto';
import os from 'node:os';
import path from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { readBoundedFixText } from '../../shared/fix/read-fix-text.js';
import { writeFileAtomic } from '../../shared/system/atomic-write.js';
import { isRecord } from '../../shared/system/is-record.js';
import type {
  OsvRecord,
  OsvVulnerability,
  PackageVersion,
  VulnerabilityLookupOptions,
} from '../types/osv-vulnerability.js';

const osvOrigin = 'https://api.osv.dev';
const maxBatchSize = 1000;
const detailConcurrency = 8;
const requestTimeoutMs = 30_000;
const maxAttempts = 3;
const retryBackoffMs = 250;
const millisecondsPerSecond = 1000;
const maxCacheLifetimeSeconds = 24 * 60 * 60;
const maxCacheBytes = 32 * 1024 * 1024;
const retryStatuses = new Set([429, 500, 502, 503, 504]);
const retryNetworkCodes = new Set([
  'ECONNRESET',
  'ETIMEDOUT',
  'EAI_AGAIN',
  'EPIPE',
  'UND_ERR_CONNECT_TIMEOUT',
  'UND_ERR_HEADERS_TIMEOUT',
  'UND_ERR_BODY_TIMEOUT',
  'UND_ERR_SOCKET',
]);
const cacheFileName = 'osv-ecosystem-v2.json';
const legacyCacheFileName = 'osv-npm-v1.json';
const loopbackHosts = new Set(['127.0.0.1', '[::1]', 'localhost']);

function configuredService() {
  const configured = process.env.LOADWISE_OSV_URL;
  let parsed: URL;
  const invalidOrigin = 'LOADWISE_OSV_URL needs an HTTPS origin or a loopback HTTP origin.';
  try {
    parsed = new URL(configured || osvOrigin);
  } catch {
    throw new Error(invalidOrigin);
  }
  const { protocol, hostname, origin, username, password, pathname, search, hash } = parsed;
  const loopback = loopbackHosts.has(hostname);
  if (
    (protocol !== 'https:' && !(protocol === 'http:' && loopback)) ||
    username ||
    password ||
    pathname !== '/' ||
    search ||
    hash
  ) {
    throw new Error(invalidOrigin);
  }
  return { origin, loopback };
}

function cacheLifetime(): number {
  const configured = process.env.LOADWISE_OSV_CACHE_TTL_SECONDS;
  if (configured === undefined) return maxCacheLifetimeSeconds * millisecondsPerSecond;
  const seconds = Number(configured);
  if (!/^\d+$/.test(configured) || seconds > maxCacheLifetimeSeconds) {
    throw new Error('LOADWISE_OSV_CACHE_TTL_SECONDS needs a whole number from 0 to 86400.');
  }
  return seconds * millisecondsPerSecond;
}

function cacheFilename(origin: string): string {
  if (origin === osvOrigin) return cacheFileName;
  const originKey = createHash('sha256').update(origin).digest('hex');
  return `osv-ecosystem-v2-${originKey}.json`;
}

function cachePaths(
  origin: string,
  loopback: boolean,
  directory: string | undefined,
  lifetime: number,
): { cachePath?: string; legacyPath?: string } {
  const root = directory ?? (loopback ? undefined : defaultCacheDirectory());
  if (lifetime === 0 || !root) return {};
  return {
    cachePath: path.join(root, cacheFilename(origin)),
    ...(origin === osvOrigin && { legacyPath: path.join(root, legacyCacheFileName) }),
  };
}

function defaultCacheDirectory() {
  const home = os.homedir();
  const base =
    process.platform === 'win32'
      ? process.env.LOCALAPPDATA || path.join(home, 'AppData', 'Local')
      : process.platform === 'darwin'
        ? path.join(home, 'Library', 'Caches')
        : process.env.XDG_CACHE_HOME || path.join(home, '.cache');
  return path.join(base, 'loadwise');
}

interface QueryEntry {
  at: number;
  ids: string[];
}

interface VulnerabilityEntry {
  at: number;
  vulnerability: OsvVulnerability;
}

// Answers by `name@version`, and vulnerability records by id, each stamped with when it was
// fetched.
interface OsvCache {
  queries: Record<string, QueryEntry>;
  vulnerabilities: Record<string, VulnerabilityEntry>;
}

// One package@version of a batch query; later pages of a long answer name their token.
interface OsvQuery {
  package: { name: string; ecosystem: string };
  version: string;
  page_token?: string;
}

interface OsvBatchResult {
  vulns?: { id: string }[];
  next_page_token?: string;
}

function stringList(values: unknown): boolean {
  return Array.isArray(values) && values.every((value) => typeof value === 'string' && value.length > 0);
}

function validCachedRecord(record: OsvVulnerability, id: string): boolean {
  return (
    isRecord(record) &&
    typeof record.id === 'string' &&
    record.id.length > 0 &&
    typeof record.summary === 'string' &&
    typeof record.withdrawn === 'boolean' &&
    stringList(record.aliases) &&
    (record.id === id || record.aliases.includes(id)) &&
    Array.isArray(record.severity) &&
    Array.isArray(record.affected)
  );
}

function readCache(cachePath: string | undefined, now: number, lifetime: number): OsvCache {
  const empty: OsvCache = { queries: Object.create(null), vulnerabilities: Object.create(null) };
  if (!cachePath) return empty;
  let cache: Partial<OsvCache> | null;
  try {
    const text = readBoundedFixText(cachePath, maxCacheBytes);
    if (!text) return empty;
    cache = JSON.parse(text);
  } catch {
    // A missing, corrupt or unreadable cache only costs speed: every package is looked up again.
    return empty;
  }
  if (!cache || typeof cache !== 'object') return empty;
  const isFresh = (entry: { at: number } | undefined) =>
    entry && typeof entry.at === 'number' && entry.at <= now && now - entry.at < lifetime;
  const freshEntries = <Entry extends { at: number }>(
    bucket: Record<string, Entry> | undefined,
    isValid: (entry: Entry, key: string) => boolean,
  ): Record<string, Entry> => {
    const result: Record<string, Entry> = Object.create(null);
    if (!bucket || typeof bucket !== 'object' || Array.isArray(bucket)) return result;
    for (const [key, entry] of Object.entries(bucket)) {
      if (isFresh(entry) && isValid(entry, key)) result[key] = entry;
    }
    return result;
  };
  return {
    queries: freshEntries(cache.queries, (entry) => stringList(entry.ids)),
    vulnerabilities: freshEntries(cache.vulnerabilities, (entry, id) => validCachedRecord(entry.vulnerability, id)),
  };
}

// A cache that cannot be written only costs speed, so failures here must not fail the check.
function writeCache(cachePath: string, cache: OsvCache) {
  try {
    fs.mkdirSync(path.dirname(cachePath), { recursive: true, mode: 0o700 });
    writeFileAtomic(cachePath, JSON.stringify(cache), 0o600);
  } catch {
    // Ignored on purpose; see above.
  }
}

// Node fetch wraps a system error in TypeError.cause.
function networkErrorCode(error: unknown): string | undefined {
  if (!isRecord(error)) return;
  const code = isRecord(error.cause) ? error.cause.code : error.code;
  return typeof code === 'string' ? code : undefined;
}

interface OsvBatchBody {
  results?: OsvBatchResult[];
}

function isBatchResult(value: unknown): value is OsvBatchResult {
  return (
    isRecord(value) &&
    (value.vulns === undefined ||
      (Array.isArray(value.vulns) && value.vulns.every((entry) => isRecord(entry) && typeof entry.id === 'string'))) &&
    (value.next_page_token === undefined || typeof value.next_page_token === 'string')
  );
}

function isBatchBody(value: unknown): value is OsvBatchBody {
  return (
    isRecord(value) &&
    (value.results === undefined || (Array.isArray(value.results) && value.results.every(isBatchResult)))
  );
}

function isVulnerabilityRecord(value: unknown): value is OsvRecord {
  return isRecord(value) && typeof value.id === 'string';
}

interface OsvTransport {
  origin: string;
  fetchImpl: typeof fetch;
  retries: RetryBudget;
}

interface RetryWindow {
  signal: AbortSignal;
  deadline: number;
}

// Concurrent detail requests spend the same elapsed time when their retries overlap.
class RetryBudget {
  private remainingMs = requestTimeoutMs;
  private active = 0;
  private window?: RetryWindow;

  enter() {
    this.window ??= {
      signal: AbortSignal.timeout(Math.ceil(this.remainingMs)),
      deadline: performance.now() + this.remainingMs,
    };
    this.active++;
    return this.window;
  }

  leave() {
    if (--this.active === 0 && this.window) {
      this.remainingMs = Math.max(0, this.window.deadline - performance.now());
      this.window = undefined;
    }
  }
}

function retryDelay(response: Response | undefined, attempt: number): number {
  const header = response?.headers.get('Retry-After')?.trim();
  if (header && /^\d+$/.test(header)) return Number(header) * millisecondsPerSecond;
  const retryAt = header ? Date.parse(header) : Number.NaN;
  return Number.isFinite(retryAt) ? Math.max(0, retryAt - Date.now()) : retryBackoffMs * 2 ** attempt;
}

async function requestAttempt(fetchImpl: typeof fetch, url: string, signal: AbortSignal, init?: RequestInit) {
  try {
    signal.throwIfAborted();
    const response = await fetchImpl(url, { ...init, signal, redirect: 'error' });
    // The connection can drop after the headers arrive while the body is still streaming.
    const body: unknown = response.ok ? await response.json() : undefined;
    return { response, body };
  } catch (error) {
    if (error instanceof SyntaxError)
      throw new Error(`The OSV vulnerability database returned an unexpected answer for ${url}. Retry later.`);
    const code = networkErrorCode(error);
    const detail = code ?? (error instanceof Error ? error.message : String(error));
    const failure = new Error(
      `Could not reach the OSV vulnerability database (${detail}). Check the network connection and retry.`,
    );
    if (signal.aborted || !code || !retryNetworkCodes.has(code)) throw failure;
    return { failure };
  }
}

// A body is accepted only when the caller's guard confirms the part of its shape the report reads.
async function requestJson<Body>(
  transport: OsvTransport,
  requestPath: string,
  isBody: (value: unknown) => value is Body,
  init?: RequestInit,
): Promise<Body> {
  const url = `${transport.origin}${requestPath}`;
  let signal = AbortSignal.timeout(requestTimeoutMs);
  let retryWindow: RetryWindow | undefined;
  try {
    for (let attempt = 0; ; attempt++) {
      const { response, failure, body } = await requestAttempt(transport.fetchImpl, url, signal, init);
      if (response?.ok) {
        if (isBody(body)) return body;
        throw new Error(`The OSV vulnerability database returned an unexpected answer for ${url}. Retry later.`);
      }
      await response?.body?.cancel().catch(() => {});
      const error = response
        ? new Error(`The OSV vulnerability database answered HTTP ${response.status} for ${url}.`)
        : failure;
      if (attempt + 1 >= maxAttempts || (response && !retryStatuses.has(response.status))) throw error;
      retryWindow ??= transport.retries.enter();
      signal = retryWindow.signal;
      const wait = retryDelay(response, attempt);
      if (signal.aborted || wait >= retryWindow.deadline - performance.now()) throw error;
      if (wait > 0)
        await delay(wait, undefined, { signal }).catch(() => {
          throw error;
        });
    }
  } finally {
    if (retryWindow) transport.retries.leave();
  }
}

// Keeps what the report needs, so the cache stays small.
function summarizeVulnerability(vulnerability: OsvRecord): OsvVulnerability {
  return {
    id: vulnerability.id,
    aliases: vulnerability.aliases ?? [],
    summary: vulnerability.summary ?? '',
    withdrawn: Boolean(vulnerability.withdrawn),
    severity: vulnerability.severity ?? [],
    databaseSeverity: vulnerability.database_specific?.severity,
    affected: (vulnerability.affected ?? []).flatMap(({ package: affectedPackage, ranges, versions }) =>
      affectedPackage?.ecosystem === 'npm' || affectedPackage?.ecosystem === 'crates.io'
        ? [
            {
              name: affectedPackage.name,
              ...(affectedPackage.ecosystem === 'crates.io' && { ecosystem: 'crates.io' as const }),
              ranges: ranges === undefined ? [] : ranges,
              versions: versions === undefined ? [] : versions,
            },
          ]
        : [],
    ),
  };
}

async function requestBatch(transport: OsvTransport, queries: OsvQuery[]): Promise<OsvBatchResult[]> {
  const body = await requestJson(transport, '/v1/querybatch', isBatchBody, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ queries }),
  });
  if (!Array.isArray(body.results) || body.results.length !== queries.length) {
    throw new Error('The OSV vulnerability database returned an unexpected answer to the batch query.');
  }
  return body.results;
}

// OSV pages a query's results with next_page_token; only the queries that have more pages are sent
// again. The cap stops a server that keeps answering with a token from looping forever.
const maxBatchPages = 100;

async function queryBatch(transport: OsvTransport, packages: readonly PackageVersion[]): Promise<string[][]> {
  const idLists: string[][] = packages.map(() => []);
  let pending: { index: number; query: OsvQuery }[] = packages.map(({ name, version, ecosystem = 'npm' }, index) => ({
    index,
    query: { package: { name, ecosystem }, version },
  }));
  for (let page = 0; pending.length; page++) {
    if (page === maxBatchPages) {
      throw new Error('The OSV vulnerability database kept paging the batch query. Retry later.');
    }
    const results = await requestBatch(
      transport,
      pending.map(({ query }) => query),
    );
    const nextPending: typeof pending = [];
    results.forEach((result, position) => {
      const { index, query } = pending[position];
      for (const { id } of result.vulns ?? []) idLists[index].push(id);
      if (result.next_page_token) nextPending.push({ index, query: { ...query, page_token: result.next_page_token } });
    });
    pending = nextPending;
  }
  return idLists;
}

async function fetchVulnerabilities(transport: OsvTransport, ids: readonly string[]) {
  const fetched: [string, OsvVulnerability][] = [];
  const pending = [...ids];
  const workers = Array.from({ length: Math.min(detailConcurrency, pending.length) }, async () => {
    for (let id = pending.pop(); id !== undefined; id = pending.pop()) {
      const detail = await requestJson(transport, `/v1/vulns/${encodeURIComponent(id)}`, isVulnerabilityRecord);
      fetched.push([id, summarizeVulnerability(detail)]);
    }
  });
  await Promise.all(workers);
  return fetched;
}

function packageKey({ name, version, ecosystem = 'npm' }: PackageVersion): string {
  // Preserve the npm cache format for existing users.
  return ecosystem === 'npm' ? `${name}@${version}` : `${ecosystem}:${name}@${version}`;
}

function isNpmPackage({ ecosystem = 'npm' }: PackageVersion): boolean {
  return ecosystem === 'npm';
}

function findMissingAdvisoryDetails(packages: readonly PackageVersion[], cache: OsvCache, legacyCache: () => OsvCache) {
  const missingIds = new Set<string>();
  const legacyDetails = new Map<string, VulnerabilityEntry>();
  for (const entry of packages) {
    for (const id of cache.queries[packageKey(entry)].ids) {
      if (cache.vulnerabilities[id]) continue;
      const legacy = isNpmPackage(entry) && legacyCache().vulnerabilities[id];
      if (legacy) legacyDetails.set(id, legacy);
      else missingIds.add(id);
    }
  }
  return { missingIds, legacyDetails };
}

// Resolves to a map of package identities to their advisories.
async function findVulnerabilities(
  packages: readonly PackageVersion[],
  { fetchImpl = fetch, cacheDirectory, now = Date.now() }: VulnerabilityLookupOptions = {},
) {
  const { origin, loopback } = configuredService();
  const lifetime = cacheLifetime();
  const { cachePath, legacyPath } = cachePaths(origin, loopback, cacheDirectory, lifetime);
  const cache = readCache(cachePath, now, lifetime);
  let legacy: OsvCache | undefined;
  const legacyCache = () => (legacy ??= readCache(legacyPath, now, lifetime));
  const transport: OsvTransport = {
    origin,
    fetchImpl,
    retries: new RetryBudget(),
  };
  const uncached: PackageVersion[] = [];
  const seenUncached = new Set<string>();
  for (const entry of packages) {
    const key = packageKey(entry);
    if (cache.queries[key] || seenUncached.has(key)) continue;
    const reused = isNpmPackage(entry) && legacyCache().queries[key];
    if (reused) {
      cache.queries[key] = reused;
      continue;
    }
    seenUncached.add(key);
    uncached.push(entry);
  }
  for (let start = 0; start < uncached.length; start += maxBatchSize) {
    const batch = uncached.slice(start, start + maxBatchSize);
    const idLists = await queryBatch(transport, batch);
    batch.forEach((entry, index) => {
      cache.queries[packageKey(entry)] = { at: now, ids: idLists[index] };
    });
  }
  // Legacy summaries contain only npm records. Never write them into the ecosystem-aware detail cache.
  const { missingIds, legacyDetails } = findMissingAdvisoryDetails(packages, cache, legacyCache);
  for (const [requestedId, vulnerability] of await fetchVulnerabilities(transport, [...missingIds])) {
    const entry = { at: now, vulnerability };
    cache.vulnerabilities[requestedId] = entry;
    cache.vulnerabilities[vulnerability.id] = entry;
  }
  if (cachePath && (uncached.length || missingIds.size)) writeCache(cachePath, cache);
  const found = new Map<string, OsvVulnerability[]>();
  for (const entry of packages) {
    const key = packageKey(entry);
    // Adjacent pages may overlap. Older caches can also contain repeated IDs.
    const vulnerabilities = [...new Set(cache.queries[key].ids)]
      .map((id) => (cache.vulnerabilities[id] ?? legacyDetails.get(id))?.vulnerability)
      .filter((vulnerability): vulnerability is OsvVulnerability => Boolean(vulnerability && !vulnerability.withdrawn));
    if (vulnerabilities.length) found.set(key, vulnerabilities);
  }
  return found;
}

export { findVulnerabilities, defaultCacheDirectory, packageKey };
