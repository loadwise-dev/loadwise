import { spawnSync } from 'node:child_process';
import { createHash, randomUUID } from 'node:crypto';
import { copyFile, mkdir, mkdtemp, readFile, rename, rm, writeFile } from 'node:fs/promises';
import { homedir, tmpdir } from 'node:os';
import { basename, join } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { packagePath } from '../../lib/shared/package-root.js';
import type { Finding } from '../../lib/shared/types.js';

type Checker = 'perf' | 'rel' | 'sec' | 'a11y' | 'maint';
type Engine = 'js' | 'native';

interface ReviewCheck {
  rule: string;
  line: number;
  anchor: string;
  expected: number;
  baseline?: number;
  purpose?: string;
  reason: string;
  checker?: Checker;
  engines?: Engine[];
}

interface Entry {
  repository: string;
  commit: string;
  path: string;
  file: string;
  sha256: string;
  checks?: ReviewCheck[];
  coverage?: 'packaging' | 'flow';
}

interface CheckerReport {
  engine?: Engine;
  scannedFiles: number;
  findings: Finding[];
  skippedFiles?: { file: string; reason: string }[];
}

interface ScanResult {
  data?: CheckerReport;
  status: number;
  stderr: string;
}

interface CheckGroup {
  checker: Checker;
  engine: Engine;
  checks: { entry: Entry; check: ReviewCheck }[];
}

type Coverage =
  | {
      repository: string;
      commit: string;
      path: string;
      coverage: 'flow-scanned' | 'flow-skipped' | 'packaging-verified';
      checker?: Checker;
      engine?: Engine;
    }
  | {
      checker: Checker;
      engine: Engine;
      coverage: 'incomplete';
      expectedFiles: string[];
      scannedFiles: number;
      skippedFiles: NonNullable<CheckerReport['skippedFiles']>;
      reason: string;
    };

const manifestPath = packagePath('bench/holdout/manifest.json');
const cliPath = packagePath('dist/bin/loadwise.js');
// POSIX temporary directories are commonly shared by multiple accounts. The cache survives separate invocations.
const workRoot = process.platform === 'win32' ? join(tmpdir(), 'AI-Work') : join(homedir(), '.cache', 'loadwise');
const cacheRoot = join(workRoot, 'loadwise-heldout-upstream');
const allowedOptions = new Set(['--fetch', '--ci', '--strict', '--json']);
const maxFileBytes = 512 * 1024;
const fetchTimeoutMs = 10_000;
const scanTimeoutMs = 30_000;
const maxFetchAttempts = 3;
const initialRetryMs = 500;

function verifyHash(bytes: Buffer, entry: Entry) {
  if (createHash('sha256').update(bytes).digest('hex') !== entry.sha256) {
    throw new Error(`Digest mismatch for ${entry.repository}/${entry.path} at ${entry.commit}`);
  }
}

async function boundedSource(response: Response): Promise<Buffer | undefined> {
  if (Number(response.headers.get('content-length')) > maxFileBytes) {
    await response.body?.cancel();
    return;
  }
  if (!response.body) throw new Error('Source response body is missing');
  const chunks: Uint8Array[] = [];
  let receivedBytes = 0;
  for await (const chunk of response.body) {
    receivedBytes += chunk.byteLength;
    if (receivedBytes > maxFileBytes) return;
    chunks.push(chunk);
  }
  return Buffer.concat(chunks);
}

async function download(entry: Entry): Promise<Buffer> {
  const url = new URL(`/${entry.repository}/${entry.commit}/${entry.path}`, 'https://raw.githubusercontent.com');
  let failure: unknown;
  for (let attempt = 0; attempt < maxFetchAttempts; attempt++) {
    if (attempt > 0) await delay(initialRetryMs * 2 ** (attempt - 1));
    try {
      const response = await fetch(url, { signal: AbortSignal.timeout(fetchTimeoutMs), redirect: 'error' });
      if (!response.ok) {
        await response.body?.cancel();
        failure = new Error(`HTTP ${response.status}`);
        if (response.status < 500 && response.status !== 408 && response.status !== 429) break;
        continue;
      }
      const bytes = await boundedSource(response);
      if (bytes) return bytes;
      failure = new Error('Source exceeds the byte limit');
      break;
    } catch (error) {
      failure = error;
    }
  }
  const detail = failure instanceof Error ? failure.message : String(failure);
  throw new Error(`Unable to fetch ${entry.repository}/${entry.path} at ${entry.commit}: ${detail}`);
}

async function loadEvidence(entry: Entry, useNetwork: boolean, cacheDirectory: string) {
  if (!/^[\w][\w.-]*$/.test(entry.file)) throw new Error(`Invalid cache filename: ${entry.file}`);
  const filePath = join(cacheDirectory, entry.file);
  let bytes;
  try {
    bytes = await readFile(filePath);
  } catch (error) {
    if (!(error instanceof Error) || !('code' in error) || error.code !== 'ENOENT') throw error;
    if (!useNetwork) {
      throw new Error(
        `Missing cached ${entry.file}. Run npm run bench:holdout -- --fetch to hydrate the pinned files.`,
      );
    }
    bytes = await download(entry);
    verifyHash(bytes, entry);
    await mkdir(cacheDirectory, { recursive: true, mode: 0o700 });
    const pending = join(cacheDirectory, `${entry.file}.${randomUUID()}.tmp`);
    await writeFile(pending, bytes, { flag: 'wx' });
    await rename(pending, filePath);
  }
  verifyHash(bytes, entry);
  const lines = bytes.toString('utf8').split(/\r?\n/);
  for (const check of entry.checks ?? []) {
    if (!lines[check.line - 1]?.includes(check.anchor)) {
      throw new Error(`Missing review anchor in ${entry.repository}/${entry.path} at line ${check.line}`);
    }
  }
  return { bytes, lines };
}

function scan(files: string[], scanDirectory: string, checker: Checker = 'perf', engine: Engine = 'js'): ScanResult {
  const targets = checker === 'maint' ? ['.'] : [...files, '--engine', engine];
  const result = spawnSync(process.execPath, [cliPath, checker, ...targets, '--json'], {
    cwd: scanDirectory,
    env: { ...process.env, LOADWISE_CRASH_REPORTS: '0', LOADWISE_SENTRY_DSN: '', LOADWISE_NO_CACHE: '1' },
    encoding: 'utf8',
    maxBuffer: 16 * 1024 * 1024,
    timeout: scanTimeoutMs,
    windowsHide: true,
  });
  if (result.error) return { status: 2, stderr: result.error.message };
  if (result.status !== 0 && result.status !== 1 && result.status !== 2)
    return { status: 2, stderr: `Scanner exited with status ${result.status}` };
  let data: CheckerReport | null;
  try {
    data = JSON.parse(result.stdout);
  } catch {
    return {
      status: 2,
      stderr: `Scanner could not produce JSON. Build Loadwise before running the holdout. ${result.stderr.trim()}`,
    };
  }
  if (!data || (checker !== 'maint' && data.engine !== engine) || !Array.isArray(data.findings)) {
    return { status: 2, stderr: result.stderr.trim() || `Expected a ${checker}/${engine} report` };
  }
  return { data, status: result.status, stderr: result.stderr };
}

function resultFor(entry: Entry, check: ReviewCheck, { checker, engine }: CheckGroup, findings: Finding[]) {
  const matching = findings.filter(
    (finding) =>
      typeof finding.file === 'string' &&
      basename(finding.file) === entry.file &&
      finding.ruleId === check.rule &&
      finding.line === check.line &&
      !finding.contextualReason,
  );
  const observed = matching.length;
  const verdict = observed === check.expected ? 'pass' : observed === check.baseline ? 'known-gap' : 'new-mismatch';
  return {
    repository: entry.repository,
    commit: entry.commit,
    path: entry.path,
    checker,
    engine,
    rule: check.rule,
    purpose: check.purpose ?? 'holdout',
    line: check.line,
    expected: check.expected,
    observed,
    verdict,
    reason: check.reason,
    findingIds: matching.map((finding) => finding.id),
  };
}

function flowCoverage(entry: Entry, lines: string[], scanDirectory: string): Coverage {
  const { data, status, stderr } = scan([entry.file], scanDirectory);
  const isFlowSource = lines.some((line) => line.includes('@flow'));
  const scanned = status !== 2 && data?.scannedFiles === 1 && !data.skippedFiles?.length;
  const explicitlySkipped =
    status === 2 &&
    data?.scannedFiles === 0 &&
    data.skippedFiles?.length === 1 &&
    basename(data.skippedFiles[0].file) === entry.file &&
    stderr.includes('Flow syntax is not supported');
  if (!isFlowSource || !(scanned || explicitlySkipped)) {
    throw new Error(`Unclassified Flow coverage result for ${entry.repository}/${entry.path}`);
  }
  return {
    repository: entry.repository,
    commit: entry.commit,
    path: entry.path,
    checker: 'perf',
    engine: 'js',
    coverage: scanned ? 'flow-scanned' : 'flow-skipped',
  };
}

function groupChecks(entries: Entry[]) {
  const groups = new Map<string, CheckGroup>();
  for (const entry of entries) {
    if (!entry.checks?.length) throw new Error(`Missing reviewed checks for ${entry.repository}/${entry.path}`);
    for (const check of entry.checks) {
      const checker = check.checker ?? 'perf';
      const engines = check.engines ?? ['js' as const];
      if (
        !['perf', 'rel', 'sec', 'a11y', 'maint'].includes(checker) ||
        (checker === 'maint' && engines.includes('native')) ||
        !['holdout', 'regression', 'tuning'].includes(check.purpose ?? 'holdout') ||
        !engines.length ||
        engines.some((engine) => !['js', 'native'].includes(engine))
      ) {
        throw new Error(`Unsupported checker or engine for ${entry.repository}/${entry.path} ${check.rule}`);
      }
      for (const engine of new Set(engines)) {
        const key = `${checker}/${engine}`;
        const group = groups.get(key) ?? { checker, engine, checks: [] };
        group.checks.push({ entry, check });
        groups.set(key, group);
      }
    }
  }
  return groups.values();
}

async function collectChecks(manifest: Entry[], useNetwork: boolean, cacheDirectory: string, scanDirectory: string) {
  const diagnostics = [];
  const coverage: Coverage[] = [];
  const sourceEntries: Entry[] = [];
  for (const entry of manifest) {
    const { bytes, lines } = await loadEvidence(entry, useNetwork, cacheDirectory);
    if (entry.coverage === 'packaging') {
      if (
        !lines.some((line) => line.includes('. prepare_vscode.sh')) ||
        !lines.some((line) => line.includes('npm run gulp vscode-min-prepack'))
      ) {
        throw new Error(`Missing packaging evidence for ${entry.repository}`);
      }
      coverage.push({
        repository: entry.repository,
        commit: entry.commit,
        path: entry.path,
        coverage: 'packaging-verified',
      });
    } else {
      // Scan the bytes we verified, even if another process changes the shared cache.
      await writeFile(join(scanDirectory, entry.file), bytes, { flag: 'wx' });
      if (entry.coverage === 'flow') coverage.push(flowCoverage(entry, lines, scanDirectory));
      else sourceEntries.push(entry);
    }
  }

  for (const group of groupChecks(sourceEntries)) {
    const { checker, engine, checks } = group;
    const expectedFiles = new Set(checks.map(({ entry }) => entry.file));
    // Maintainability scans a directory. Do not mix its inventory with files for other checkers.
    let directory = scanDirectory;
    if (checker === 'maint') {
      directory = await mkdtemp(join(scanDirectory, 'maint-'));
      for (const file of expectedFiles) await copyFile(join(scanDirectory, file), join(directory, file));
    }
    const { data, status, stderr } = scan([...expectedFiles], directory, checker, engine);
    if (status === 2 || data?.scannedFiles !== expectedFiles.size || data?.skippedFiles?.length) {
      coverage.push({
        checker,
        engine,
        coverage: 'incomplete',
        expectedFiles: [...expectedFiles],
        scannedFiles: data?.scannedFiles ?? 0,
        skippedFiles: data?.skippedFiles ?? [],
        reason: stderr.trim() || `Scanner checked ${data?.scannedFiles ?? 0}/${expectedFiles.size} source files.`,
      });
      continue;
    }
    for (const { entry, check } of checks) diagnostics.push(resultFor(entry, check, group, data.findings));
  }

  const independent = diagnostics.filter(({ purpose }) => purpose === 'holdout');
  return {
    repositories: new Set(manifest.map((entry) => entry.repository)).size,
    diagnostics,
    coverage,
    holdout: { checks: independent.length, passed: independent.filter(({ verdict }) => verdict === 'pass').length },
  };
}

async function main(args: string[]) {
  if (args.some((option) => !allowedOptions.has(option))) {
    throw new Error('Usage: npm run bench:holdout -- [--fetch] [--ci | --strict] [--json]');
  }
  const manifestBytes = await readFile(manifestPath);
  const manifest: Entry[] = JSON.parse(manifestBytes.toString('utf8'));
  const cacheDirectory = join(cacheRoot, createHash('sha256').update(manifestBytes).digest('hex'));
  const scanDirectory = await mkdtemp(join(tmpdir(), 'loadwise-holdout-scan-'));
  let json;
  try {
    json = await collectChecks(manifest, args.includes('--fetch'), cacheDirectory, scanDirectory);
  } finally {
    await rm(scanDirectory, { recursive: true, force: true });
  }
  const { diagnostics, coverage } = json;
  if (args.includes('--json')) {
    console.log(JSON.stringify(json, null, 2));
  } else {
    for (const entry of diagnostics) {
      console.log(
        `${entry.verdict} [${entry.checker}/${entry.engine}] ${entry.repository}/${entry.path}:${entry.line} ${entry.rule} (${entry.observed} observed, ${entry.expected} expected)`,
      );
    }
    for (const entry of coverage) {
      if (entry.coverage === 'incomplete') console.log(`incomplete [${entry.checker}/${entry.engine}] ${entry.reason}`);
      else console.log(`${entry.coverage} ${entry.repository}/${entry.path}`);
    }
    console.log(
      `${json.repositories} repositories, ${diagnostics.length} diagnostic checks, ${coverage.length} coverage controls`,
    );
  }

  const mismatch = diagnostics.some((entry) => entry.verdict === 'new-mismatch');
  const strictGap = args.includes('--strict') && diagnostics.some((entry) => entry.verdict === 'known-gap');
  if (coverage.some((entry) => entry.coverage === 'incomplete')) process.exitCode = 2;
  else if ((args.includes('--ci') || args.includes('--strict')) && (mismatch || strictGap)) process.exitCode = 1;
}

main(process.argv.slice(2)).catch((error) => {
  console.error(error instanceof Error ? error.message : String(error));
  process.exitCode = 2;
});
