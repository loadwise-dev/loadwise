import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { gunzipSync, gzipSync } from 'node:zlib';
import type { ParityReport, TraceJob, TraceSet } from './go-parity-compare.js';

export interface SnapshotRun {
  repo: string;
  commit: string;
  checker: string;
  exitCode: number;
  stderr: string;
  report: ParityReport;
  trace: TraceSet;
}

const checkers = new Set(['perf', 'rel', 'maint', 'a11y']);
const commitPattern = /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/i;
const sha256 = (bytes: Buffer | string): string => createHash('sha256').update(bytes).digest('hex');
const jobHash = (job: TraceJob): string => sha256(JSON.stringify({ findings: job.outcome.findings, plans: job.plans }));

export function differingSnapshotJobs(baseline: TraceSet, candidate: TraceSet): number[] {
  const indexes = new Set([...baseline.keys(), ...candidate.keys()]);
  return [...indexes]
    .filter((index) => {
      const expected = baseline.get(index);
      const actual = candidate.get(index);
      return !expected || !actual || jobHash(expected) !== jobHash(actual);
    })
    .sort((left, right) => left - right);
}

function isName(name: unknown): name is string {
  return typeof name === 'string' && name.length > 0 && !/[\\/:\0]|(?:[. ]$)/.test(name);
}

function validFindings(findings: unknown): boolean {
  return Array.isArray(findings) && findings.every((item) => item && typeof item === 'object' && !Array.isArray(item));
}

function validateRun(run: SnapshotRun, seen: Set<string>): void {
  const { repo, checker, commit, report, trace, exitCode, stderr } = run;
  if (!isName(repo) || typeof commit !== 'string' || !commitPattern.test(commit))
    throw new Error('Invalid snapshot repository or commit');
  if (!checkers.has(checker)) throw new Error(`Unsupported snapshot checker: ${checker}`);
  if (!Number.isSafeInteger(exitCode) || exitCode < 0 || typeof stderr !== 'string')
    throw new Error('Invalid snapshot exit code or stderr');
  if (!validFindings(report?.findings) || ('engine' in report && report.engine !== 'js'))
    throw new Error('Invalid JavaScript snapshot report');
  const key = `${process.platform === 'win32' ? repo.toLowerCase() : repo}/${checker}`;
  if (seen.has(key)) throw new Error(`Duplicate snapshot run: ${key}`);
  seen.add(key);
  for (const [index, job] of trace) {
    const findings = job?.outcome?.findings;
    if (!Number.isSafeInteger(index) || index < 0 || !validFindings(findings) || !Array.isArray(job.plans))
      throw new Error(`Invalid trace job in ${key}`);
    const positions = new Set<number>();
    for (const plan of job.plans) {
      if (
        !Array.isArray(plan) ||
        plan.length !== 2 ||
        !Number.isSafeInteger(plan[0]) ||
        plan[0] < 0 ||
        plan[0] >= findings.length
      )
        throw new Error(`Invalid plan in ${key} job ${index}`);
      if (positions.has(plan[0])) throw new Error(`Duplicate plan in ${key} job ${index}`);
      positions.add(plan[0]);
    }
  }
}

export function writeSnapshot(pinPath: string, runs: Iterable<SnapshotRun>): void {
  const name = path.basename(pinPath);
  if (!isName(name) || !pinPath.endsWith(name)) throw new Error('Invalid snapshot pin path');
  const file = name + '.ndjson.gz';
  const archive = path.join(path.dirname(pinPath), file);
  for (const destination of [pinPath, archive])
    if (fs.lstatSync(destination, { throwIfNoEntry: false }))
      throw new Error(`Snapshot already exists: ${destination}`);

  // Compress one run at a time to avoid building a single string for the entire corpus.
  const members: Buffer[] = [];
  const seen = new Set<string>();
  for (const run of runs) {
    validateRun(run, seen);
    const { trace, ...metadata } = run;
    const jobs = Array.from(trace, ([index, job]) => ({
      index,
      findings: job.outcome.findings,
      plans: job.plans,
      sha256: jobHash(job),
    }));
    members.push(gzipSync(JSON.stringify({ ...metadata, jobs }) + '\n'));
  }
  if (!members.length) throw new Error('Empty snapshot');
  const bytes = Buffer.concat(members);
  const pin = { version: 1, file, sha256: sha256(bytes) };
  fs.mkdirSync(path.dirname(pinPath), { recursive: true });
  fs.writeFileSync(archive, bytes, { flag: 'wx' });
  fs.writeFileSync(pinPath, JSON.stringify(pin, null, 2) + '\n', { flag: 'wx' });
}

function readArchive(pinPath: string): Buffer {
  const name = path.basename(pinPath);
  if (!isName(name) || !fs.lstatSync(pinPath).isFile()) throw new Error('Invalid snapshot pin path');
  const pin = JSON.parse(fs.readFileSync(pinPath, 'utf8'));
  if (pin?.version !== 1 || typeof pin.sha256 !== 'string') throw new Error('Invalid snapshot pin');
  if (!isName(pin.file) || pin.file.toLowerCase() === name.toLowerCase())
    throw new Error('Invalid snapshot archive path');
  const archive = path.join(path.dirname(pinPath), pin.file);
  if (!fs.lstatSync(archive).isFile()) throw new Error('Invalid snapshot archive path');
  const bytes = fs.readFileSync(archive);
  if (sha256(bytes) !== pin.sha256) throw new Error('Snapshot archive SHA-256 mismatch');
  return gunzipSync(bytes);
}

export function readSnapshot(pinPath: string): SnapshotRun[] {
  const contents = readArchive(pinPath);
  const runs: SnapshotRun[] = [];
  const seen = new Set<string>();
  const decoder = new TextDecoder('utf-8', { fatal: true });
  for (let start = 0; start < contents.length;) {
    const newline = contents.indexOf('\n', start);
    const end = newline === -1 ? contents.length : newline;
    const { jobs, ...metadata } = JSON.parse(decoder.decode(contents.subarray(start, end)));
    if (!Array.isArray(jobs)) throw new Error('Invalid snapshot jobs');
    const trace = new Map<number, TraceJob>();
    for (const { index, findings, plans, sha256 } of jobs) {
      if (trace.has(index)) throw new Error(`Duplicate snapshot job ${index}`);
      const job = { outcome: { findings }, plans };
      if (jobHash(job) !== sha256) throw new Error(`Snapshot job ${index} SHA-256 mismatch`);
      trace.set(index, job);
    }
    const run: SnapshotRun = { ...metadata, trace };
    validateRun(run, seen);
    runs.push(run);
    start = end + 1;
  }
  if (!runs.length) throw new Error('Empty snapshot');
  return runs;
}
