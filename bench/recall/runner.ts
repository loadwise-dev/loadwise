// Runs Loadwise against the recall benchmark in bench/recall/ (public pre-fix advisories +
// deliberately vulnerable app) and verifies that every expected rule fires at its target line.
// Usage: node dist/bench/recall/runner.js [--case <id> ...] [--json]

import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { execFile } from 'node:child_process';
import type { Finding, Pillar } from '../../lib/shared/types.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { defaultTestTimeoutMilliseconds } from '../../scripts/test-timeout.js';
import type { ScanReport } from '../../types/scan.js';

interface RecallOptions {
  caseIds: string[];
  json?: boolean;
}

interface RecallCase {
  id: string;
  project: string;
  pillar: Pillar;
  ruleId: string;
  file: string;
  line: number;
  controlFile?: string;
  mode?: 'polyglot';
}

interface RecallManifest {
  cases: RecallCase[];
  projectSources?: Record<string, readonly string[]>;
}

interface CaseResult extends RecallCase {
  matched: boolean;
}

interface ControlResult {
  id: string;
  pillar: Pillar;
  ruleId: string;
  file: string;
  lines: (number | undefined)[];
}

const RECALL_DIR = packagePath('bench/recall');
const MANIFEST_PATH = path.join(RECALL_DIR, 'manifest.json');
const CLI_PATH = packagePath('dist/bin/loadwise.js');
const PILLAR_KEYS = {
  perf: 'performance',
  rel: 'reliability',
  maint: 'maintainability',
  sec: 'security',
  a11y: 'accessibility',
} as const satisfies Record<Pillar, string>;
// Each checker owns a compiler process and buffers its output, even on hosts with many cores.
const MAX_CONCURRENT_SCANS = 4;
const SCAN_CONCURRENCY = Math.min(MAX_CONCURRENT_SCANS, Math.max(1, Math.floor(os.availableParallelism() / 2)));
const MAX_OUTPUT_BYTES = 64 * 1024 * 1024;
const LINE_TOLERANCE = 1;

function parseArgs(argv: readonly string[]): RecallOptions {
  const options: RecallOptions = { caseIds: [] };
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === '--case') {
      const caseId = argv[++i];
      if (!caseId || caseId.startsWith('-')) throw new Error('--case requires a case ID.');
      options.caseIds.push(caseId);
    } else if (argv[i] === '--json') options.json = true;
    else throw new Error(`Unknown argument: ${argv[i]}`);
  }
  return options;
}

interface CheckerReport {
  findings?: Finding[];
  scannedFiles?: number;
  sourceScannedFiles?: number;
  skippedFiles?: number | unknown[];
  skippedRules?: readonly string[];
  partialRules?: readonly string[];
}

type CombinedReport = Partial<Record<(typeof PILLAR_KEYS)[Pillar], CheckerReport | null>> &
  Pick<ScanReport, '_coverage'>;

interface CliRun {
  status: number | null;
  signal: NodeJS.Signals | null;
  stdout: string;
  stderr: string;
  launchError?: Error;
}

// Source checkers report relative to their working directory. Use the fixture so every checker reports relative to
// the same project.
function runCli(args: readonly string[], projectDir: string): Promise<CliRun> {
  return new Promise((resolve) => {
    execFile(
      process.execPath,
      [CLI_PATH, ...args],
      {
        cwd: projectDir,
        encoding: 'utf8',
        maxBuffer: MAX_OUTPUT_BYTES,
        timeout: defaultTestTimeoutMilliseconds,
        windowsHide: true,
      },
      (error, stdout, stderr) => {
        if (!error) resolve({ status: 0, signal: null, stdout, stderr });
        else if (typeof error.code === 'number') resolve({ status: error.code, signal: null, stdout, stderr });
        // A string code is a launch or output-size failure, which also kills the child.
        else if (error.code) resolve({ status: null, signal: null, stdout, stderr, launchError: error });
        else resolve({ status: null, signal: error.signal ?? null, stdout, stderr });
      },
    );
  });
}

function parseCliReport(result: CliRun, incomplete: string): (CheckerReport & CombinedReport) | null {
  if (result.launchError) throw new Error(`${incomplete}: ${result.launchError.message}`);
  if (result.status !== 0 && result.status !== 1) {
    const reason = result.signal ? `signal ${result.signal}` : `exit status ${result.status}`;
    const details = result.stderr.trim();
    throw new Error(`${incomplete}: ${reason}${details ? `\n${details}` : ''}`);
  }
  return result.stdout.trim() ? JSON.parse(result.stdout) : null;
}

interface ScanRequest {
  projectDir: string;
  pillar: Pillar;
  expectedProjectFiles?: number;
  polyglotFiles?: readonly string[];
  ruleIds: Set<string>;
}

async function scanProject({
  projectDir,
  pillar,
  expectedProjectFiles,
  polyglotFiles,
  ruleIds,
}: ScanRequest): Promise<Finding[]> {
  if (polyglotFiles && pillar !== 'perf' && pillar !== 'rel' && pillar !== 'sec')
    throw new Error(`Unsupported polyglot recall checker: ${pillar}.`);
  // Recall measures detection, so findings the default visibility policy hides still count, as in project mode.
  const args = polyglotFiles
    ? [pillar, 'polyglot', ...polyglotFiles, '--json', '--include-contextual']
    : ['check', projectDir, '--only', pillar, '--json', '--include-contextual'];
  const result = await runCli(args, projectDir);
  const incomplete = `Incomplete scan for ${path.basename(projectDir)} (${pillar})`;
  const parsed = parseCliReport(result, incomplete);
  const key = PILLAR_KEYS[pillar];
  if (!polyglotFiles && parsed?._coverage?.[key]?.status === 'incomplete')
    throw new Error(`${incomplete}: checker reported incomplete coverage.`);
  const report = polyglotFiles ? parsed : parsed?.[key];
  if (!report || !Array.isArray(report.findings)) throw new Error(`${incomplete}: missing checker findings.`);
  for (const ruleId of ruleIds) {
    if (report.skippedRules?.includes(ruleId) || report.partialRules?.includes(ruleId))
      throw new Error(`${incomplete}: incomplete coverage for ${ruleId}.`);
  }
  const expectedFiles = polyglotFiles?.length ?? expectedProjectFiles;
  const mode = polyglotFiles ? 'polyglot' : 'project';
  const scannedFiles =
    !polyglotFiles && pillar === 'sec' ? (report.sourceScannedFiles ?? report.scannedFiles) : report.scannedFiles;
  if (expectedFiles !== undefined && scannedFiles !== expectedFiles) {
    throw new Error(
      `${incomplete}: expected ${expectedFiles} ${mode} source files; scanned ${scannedFiles ?? 'unknown'}.`,
    );
  }
  const skipped = Array.isArray(report.skippedFiles) ? report.skippedFiles.length : report.skippedFiles;
  if (skipped) {
    throw new Error(`${incomplete}: checker reported skipped ${mode} files.`);
  }
  return report.findings;
}

function caseProjectDir(entry: RecallCase): string {
  return path.join(RECALL_DIR, 'cases', entry.project);
}

function isSourceLine(line: number | undefined): line is number {
  return line !== undefined && Number.isSafeInteger(line) && line > 0;
}

function selectCases(manifest: RecallManifest, caseIds: readonly string[]): RecallCase[] {
  const requested = new Set(caseIds);
  const cases = requested.size ? manifest.cases.filter((entry) => requested.has(entry.id)) : manifest.cases;
  const ids = new Set<string>();
  const targetOwners = new Map<string, string>();
  for (const entry of cases) {
    if (ids.has(entry.id)) throw new Error(`Duplicate recall case ID: ${entry.id}.`);
    ids.add(entry.id);
    if (!isSourceLine(entry.line)) throw new Error(`Invalid recall target line for ${entry.id}.`);
    // Changing the control or spelling a path differently must not count the same target twice.
    const file = path.resolve(caseProjectDir(entry), entry.file.replaceAll('\\', '/'));
    const target = JSON.stringify([entry.pillar, entry.mode, entry.ruleId, file, entry.line]);
    const owner = targetOwners.get(target);
    if (owner !== undefined) throw new Error(`Duplicate recall target for ${owner} and ${entry.id}.`);
    targetOwners.set(target, entry.id);
  }
  for (const id of requested) {
    if (!ids.has(id)) throw new Error(`Unknown recall case: ${id}.`);
  }
  if (!cases.length) throw new Error('No recall cases in the manifest.');
  return cases;
}

function verifyProjectInventory(projectDir: string, expected: readonly string[]): void {
  const expectedFiles = new Set(expected);
  if (expectedFiles.size !== expected.length)
    throw new Error(`Duplicate project source inventory paths for recall fixture ${path.basename(projectDir)}.`);
  // A count proves coverage only when the fixture has no other inputs to substitute for an excluded source.
  for (const file of fs.readdirSync(projectDir, { recursive: true, withFileTypes: true })) {
    const relative = path.relative(projectDir, path.join(file.parentPath, file.name)).split(path.sep).join('/');
    if (file.isDirectory() || (relative === 'package.json' && file.isFile())) continue;
    if (!file.isFile() || !expectedFiles.delete(relative))
      throw new Error(`Unexpected project recall input ${path.basename(projectDir)}/${relative}.`);
  }
  if (expectedFiles.size)
    throw new Error(`Project source inventory does not match recall fixture ${path.basename(projectDir)}.`);
}

function projectCoverage(cases: readonly RecallCase[], manifest: RecallManifest): Map<string, number> {
  const verifiedCounts = new Map<string, number>();
  for (const entry of cases) {
    if (entry.mode === 'polyglot' || !entry.controlFile) continue;
    const sources = manifest.projectSources?.[entry.project];
    if (!sources?.includes(entry.file) || !sources.includes(entry.controlFile))
      throw new Error(`Missing project source inventory for positive and control files of ${entry.id}.`);
    if (verifiedCounts.has(entry.project)) continue;
    verifyProjectInventory(caseProjectDir(entry), sources);
    verifiedCounts.set(entry.project, sources.length);
  }
  return verifiedCounts;
}

function polyglotTargets(projectDir: string, entry: RecallCase): string[] | undefined {
  if (entry.mode !== 'polyglot') return;
  // With no other fixture inputs, the reported total proves that both files were scanned.
  const files = entry.controlFile ? [entry.file, entry.controlFile] : [entry.file];
  return files.map((file) => {
    const target = path.resolve(projectDir, file.replaceAll('\\', '/'));
    if (!fs.statSync(target, { throwIfNoEntry: false })?.isFile()) {
      throw new Error(`Missing polyglot recall file ${entry.project}/${file}.`);
    }
    return target;
  });
}

function findingsAtFile(entry: RecallCase, file: string, findings: Finding[]): Finding[] {
  const projectDir = caseProjectDir(entry);
  const expectedFile = path.resolve(projectDir, file.replaceAll('\\', '/'));
  return findings.filter(
    (finding: Finding) =>
      finding.ruleId === entry.ruleId &&
      finding.file !== undefined &&
      path.relative(expectedFile, path.resolve(projectDir, finding.file.replaceAll('\\', '/'))) === '',
  );
}

function evaluateCase(entry: RecallCase, findings: Finding[], claimed = new Set<Finding>()): CaseResult {
  let earliest: Finding | undefined;
  for (const finding of findingsAtFile(entry, entry.file, findings)) {
    if (!isSourceLine(finding.line) || Math.abs(finding.line - entry.line) > LINE_TOLERANCE || claimed.has(finding))
      continue;
    if (earliest?.line === undefined || finding.line < earliest.line) earliest = finding;
  }
  if (earliest) claimed.add(earliest);
  return { ...entry, matched: Boolean(earliest) };
}

function evaluateControl(entry: RecallCase, file: string, findings: Finding[]): ControlResult {
  if (!fs.existsSync(path.join(caseProjectDir(entry), file)))
    throw new Error(`Missing control file ${entry.project}/${file}`);
  return {
    id: entry.id,
    pillar: entry.pillar,
    ruleId: entry.ruleId,
    file,
    lines: findingsAtFile(entry, file, findings).map((finding) => finding.line),
  };
}

// The cases share far fewer project and checker scans than they have entries, and each scan is one CLI run, so the
// distinct scans run side by side.
async function scanAll(scans: ReadonlyMap<string, ScanRequest>): Promise<Map<string, Finding[]>> {
  const findings = new Map<string, Finding[]>();
  const queue = [...scans];
  const scanNext = async (): Promise<void> => {
    for (let next = queue.shift(); next; next = queue.shift()) findings.set(next[0], await scanProject(next[1]));
  };
  await Promise.all(Array.from({ length: Math.min(SCAN_CONCURRENCY, queue.length) }, scanNext));
  return findings;
}

async function main(argv: readonly string[]): Promise<number> {
  const options = parseArgs(argv);
  const manifest: RecallManifest = JSON.parse(fs.readFileSync(MANIFEST_PATH, 'utf8'));
  const cases = selectCases(manifest, options.caseIds);
  const projectFiles = projectCoverage(cases, manifest);
  const scans = new Map<string, ScanRequest>();
  const scanKeys = cases.map((entry) => {
    const projectDir = caseProjectDir(entry);
    const polyglotFiles = polyglotTargets(projectDir, entry);
    const scanKey = JSON.stringify([projectDir, entry.pillar, polyglotFiles]);
    const scan = scans.get(scanKey);
    if (scan) scan.ruleIds.add(entry.ruleId);
    else
      scans.set(scanKey, {
        projectDir,
        pillar: entry.pillar,
        expectedProjectFiles: projectFiles.get(entry.project),
        polyglotFiles,
        ruleIds: new Set([entry.ruleId]),
      });
    return scanKey;
  });
  const findingsByScan = await scanAll(scans);
  const results: CaseResult[] = [];
  const controls: ControlResult[] = [];

  // Equal-width target windows can be matched in line order: claiming the earliest eligible finding
  // leaves every later line available for the next target. Keep output in manifest order.
  const claimed = new Set<Finding>();
  for (const [index, entry] of [...cases.entries()].sort(([, left], [, right]) => left.line - right.line)) {
    results[index] = evaluateCase(entry, findingsByScan.get(scanKeys[index]) ?? [], claimed);
  }
  for (const [index, entry] of cases.entries()) {
    if (entry.controlFile)
      controls.push(evaluateControl(entry, entry.controlFile, findingsByScan.get(scanKeys[index]) ?? []));
  }

  const hits = results.filter((r) => r.matched).length;
  const recall = Number((hits / results.length).toFixed(4));
  const failedControls = controls.filter(({ lines }) => lines.length > 0);

  if (options.json) {
    console.log(
      JSON.stringify(
        {
          total: results.length,
          hits,
          missed: results.length - hits,
          recall,
          results,
          controls,
          controlFailures: failedControls.length,
        },
        null,
        2,
      ),
    );
  } else {
    for (const r of results) {
      console.log(`${r.matched ? 'PASS' : 'MISS'} [${r.pillar}/${r.ruleId}] ${r.id} (${r.file}:${r.line})`);
    }
    console.log(`\nRecall: ${hits}/${results.length} (${(recall * 100).toFixed(1)}%)`);
    for (const control of failedControls) {
      console.log(`CONTROL FAIL [${control.pillar}/${control.ruleId}] ${control.id} (${control.file})`);
    }
    if (controls.length) console.log(`Clean controls: ${controls.length - failedControls.length}/${controls.length}`);
  }
  return hits === results.length && !failedControls.length ? 0 : 1;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) {
  main(process.argv.slice(2)).then(
    (exitCode) => {
      process.exitCode = exitCode;
    },
    (error: unknown) => {
      console.error(error instanceof Error ? error.message : String(error));
      process.exitCode = 2;
    },
  );
}
export { evaluateCase, main };
