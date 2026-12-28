// Runs Loadwise against the recall benchmark in bench/recall/ (public pre-fix advisories +
// deliberately vulnerable app) and verifies that every expected rule fires at its target line.
// Usage: node dist/bench/recall/runner.js [--case <id> ...] [--json]

import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { execFile } from 'node:child_process';
import type { Finding, Pillar } from '../../lib/shared/types.js';
import { packagePath } from '../../lib/shared/package-root.js';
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
      { cwd: projectDir, encoding: 'utf8', maxBuffer: MAX_OUTPUT_BYTES },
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

async function scanProject(
  projectDir: string,
  pillar: Pillar,
  expectedProjectFiles: number | undefined,
  polyglotFiles?: readonly string[],
): Promise<Finding[]> {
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

function evaluateCase(entry: RecallCase, findings: Finding[]): CaseResult {
  const matched = findingsAtFile(entry, entry.file, findings).some(
    (finding) => finding.line !== undefined && Math.abs(finding.line - entry.line) <= 1,
  );
  return { ...entry, matched };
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
async function scanAll(scans: ReadonlyMap<string, () => Promise<Finding[]>>): Promise<Map<string, Finding[]>> {
  const findings = new Map<string, Finding[]>();
  const queue = [...scans];
  const scanNext = async (): Promise<void> => {
    for (let next = queue.shift(); next; next = queue.shift()) findings.set(next[0], await next[1]());
  };
  await Promise.all(Array.from({ length: Math.min(SCAN_CONCURRENCY, queue.length) }, scanNext));
  return findings;
}

async function main(argv: readonly string[]): Promise<number> {
  const options = parseArgs(argv);
  const manifest: RecallManifest = JSON.parse(fs.readFileSync(MANIFEST_PATH, 'utf8'));
  for (const id of options.caseIds) {
    if (!manifest.cases.some((entry) => entry.id === id)) throw new Error(`Unknown recall case: ${id}.`);
  }
  const cases = options.caseIds.length
    ? manifest.cases.filter((entry) => options.caseIds.includes(entry.id))
    : manifest.cases;
  if (!cases.length) throw new Error('No recall cases in the manifest.');
  const projectFiles = projectCoverage(cases, manifest);
  const scans = new Map<string, () => Promise<Finding[]>>();
  const scanKeys = cases.map((entry) => {
    const projectDir = caseProjectDir(entry);
    const polyglotFiles = polyglotTargets(projectDir, entry);
    const scanKey = JSON.stringify([projectDir, entry.pillar, polyglotFiles]);
    if (!scans.has(scanKey))
      scans.set(scanKey, () => scanProject(projectDir, entry.pillar, projectFiles.get(entry.project), polyglotFiles));
    return scanKey;
  });
  const findingsByScan = await scanAll(scans);
  const results: CaseResult[] = [];
  const controls: ControlResult[] = [];

  for (const [index, entry] of cases.entries()) {
    const findings = findingsByScan.get(scanKeys[index]) ?? [];
    results.push(evaluateCase(entry, findings));
    if (entry.controlFile) controls.push(evaluateControl(entry, entry.controlFile, findings));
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
