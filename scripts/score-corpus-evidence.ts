// Keep a saved batch's inputs and timings beside the individual checker reports.
// Replaying older reports is still useful for investigation, but cannot establish their pins.
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { writeFileAtomic } from '../lib/shared/system/atomic-write.js';
import { parseJsonFile } from '../lib/shared/system/read-json.js';
import type { CorpusRepo } from './score-corpus-runner.js';
import type { RepoScope } from './score-corpus-scope.js';
import type { UnitTiming } from './score-corpus-timings.js';
import type { StoredScores } from './score-corpus-metrics.js';

export interface Producer {
  commit: string | null;
  node: string;
  typescript: string | null;
  nativeTypescript: string | null;
  runtimeDigest: string | null;
  manifestDigest: string;
  labelDigest: string;
}

export interface Provenance extends Producer {
  pins: Record<string, string>;
  engines: Record<string, string>;
  schedule: string;
  timings: UnitTiming[];
  reports: Record<string, string>;
  // Present only for a --labelled-scope run: what each repository scanned.
  scope?: Record<string, RepoScope>;
}

export function digest(text: string): string {
  return createHash('sha256').update(text).digest('hex');
}

// A checkout SHA cannot identify a stale build or locally edited rule packs.
// Hash the CLI's actual runtime inputs, independent of checkout path, mtime and Git line endings.
export function runtimeDigest(root: string, scorerRoot: string): string | null {
  const files: string[] = [];
  // --loadwise selects the checker installation. The scorer still runs from its own package.
  const resolveInput = (file: string) => path.join(file.startsWith('dist/scripts/') ? scorerRoot : root, file);
  for (const folder of [
    'dist/bin',
    'dist/lib',
    'dist/polyglot',
    'polyglot',
    'lib/performance/vendor',
    'dist/scripts',
  ]) {
    const directory = resolveInput(folder + '/');
    if (!fs.existsSync(directory)) continue;
    for (const entry of fs.readdirSync(directory, { recursive: true, withFileTypes: true })) {
      if (!entry.isFile() || !/\.(?:[cm]?js|ya?ml)$/.test(entry.name)) continue;
      const relative = path.relative(directory, path.join(entry.parentPath, entry.name)).split(path.sep).join('/');
      files.push(folder + '/' + relative);
    }
  }
  if (!files.includes('dist/bin/loadwise.js') || !files.some((file) => file.startsWith('dist/lib/'))) return null;
  // The lockfile pins transitive packages. Installed parser versions can still drift after an install.
  if (fs.existsSync(path.join(root, 'package-lock.json'))) files.push('package-lock.json');
  const manifest = path.join(root, 'package.json');
  if (fs.existsSync(manifest)) {
    const { dependencies, optionalDependencies } = parseJsonFile<{
      dependencies?: Record<string, string>;
      optionalDependencies?: Record<string, string>;
    }>(manifest);
    for (const name of Object.keys({ ...dependencies, ...optionalDependencies })) {
      const installed = `node_modules/${name}/package.json`;
      if (fs.existsSync(path.join(root, installed))) files.push(installed);
    }
  }
  const hash = createHash('sha256');
  // Keep the digest independent of the host's locale and ICU version.
  files.sort((left, right) => (left < right ? -1 : left > right ? 1 : 0));
  for (const file of files) {
    const content = fs.readFileSync(resolveInput(file), 'utf8').replaceAll('\r\n', '\n');
    hash.update(file).update('\0').update(digest(content));
  }
  return hash.digest('hex');
}

export function producer(
  root: string,
  commit: string | null | undefined,
  manifest: unknown,
  labelDigest: string,
  scorerRoot = root,
): Producer {
  const version = (folder: string) => {
    const file = path.join(root, folder, 'package.json');
    return fs.existsSync(file) ? parseJsonFile<{ version: string }>(file).version : null;
  };
  return {
    commit: commit ?? null,
    node: process.version,
    typescript: version('node_modules/typescript'),
    nativeTypescript: version('lib/performance/vendor/typescript'),
    // Undefined means exploratory mode. Even a failed Git lookup (null) should record the build.
    runtimeDigest: commit === undefined ? null : runtimeDigest(root, scorerRoot),
    manifestDigest: digest(JSON.stringify(manifest)),
    labelDigest,
  };
}

const filename = 'corpus-run.json';

export function saveEvidence(directory: string, evidence: Provenance, scanned: readonly string[]): void {
  fs.mkdirSync(directory, { recursive: true });
  for (const unit of scanned) {
    const failed = path.join(directory, unit + '.failed.json');
    const file = fs.existsSync(failed) ? failed : path.join(directory, unit + '.json');
    evidence.reports[unit] = digest(fs.readFileSync(file, 'utf8'));
  }
  writeFileAtomic(path.join(directory, filename), JSON.stringify(evidence, null, 2) + '\n');
}

export function readEvidence(directory: string): Provenance | undefined {
  const file = path.join(directory, filename);
  if (!fs.existsSync(file)) return;
  const evidence = parseJsonFile<Provenance>(file);
  if (
    !evidence ||
    !Array.isArray(evidence.timings) ||
    !evidence.schedule ||
    !evidence.reports ||
    !evidence.engines ||
    !evidence.pins
  )
    throw new Error('Invalid corpus-run.json. Save a new candidate.');
  if (
    evidence.timings.some(
      (time) =>
        !time ||
        !Number.isSafeInteger(time.ms) ||
        time.ms < 0 ||
        typeof time.repo !== 'string' ||
        typeof time.pillar !== 'string',
    )
  )
    throw new Error('Invalid corpus timing evidence.');
  return evidence;
}

interface EvidenceCheck {
  expected: Producer;
  observed: Provenance | undefined;
  repos: readonly CorpusRepo[];
  units: readonly string[];
  engines: Record<string, string>;
  replay: boolean;
}

export function evidenceFailures({ expected, observed, repos, units, engines, replay }: EvidenceCheck): string[] {
  if (!observed) return ['Missing corpus-run.json. Save new reports from the pinned checkouts.'];
  const errors: string[] = [];
  for (const key of [
    'commit',
    'node',
    'typescript',
    'nativeTypescript',
    'runtimeDigest',
    'manifestDigest',
    'labelDigest',
  ] as const) {
    if (!observed[key] || expected[key] !== observed[key])
      errors.push('Missing or different corpus provenance: ' + key);
  }
  for (const repo of repos) {
    if (observed.pins[repo.name] !== repo.commit) errors.push('Missing or different checkout pin: ' + repo.name);
  }
  const timings = new Set(observed.timings.map(({ repo, pillar }) => repo + '.' + pillar));
  for (const unit of units) {
    const repo = unit.slice(0, unit.lastIndexOf('.'));
    if (!timings.has(unit) && !timings.has(repo + '.combined')) errors.push('Missing timing: ' + unit);
    if (replay && !observed.reports[unit]) errors.push('Missing report digest: ' + unit);
    if (!engines[unit] || engines[unit] !== observed.engines[unit]) errors.push('Missing or different engine: ' + unit);
  }
  return errors;
}

export function coverageFailures(
  current: Required<Pick<StoredScores, 'scanned' | 'partial' | 'partialStandalone'>>,
  baseline: StoredScores,
  expected: number,
  allowPartial: boolean,
): string[] {
  const errors: string[] = [];
  if (!current.scanned.length || current.scanned.length !== expected)
    errors.push('All pinned checker runs are required.');
  for (const [unit, files] of Object.entries(current.partial)) {
    if (!allowPartial) errors.push('Partial coverage requires review and --allow-partial: ' + unit);
    else if (files.some((file) => !baseline.partial?.[unit]?.includes(file)))
      errors.push('Newly skipped files: ' + unit);
  }
  for (const unit of current.partialStandalone) {
    if (!baseline.partialStandalone?.includes(unit)) errors.push('Narrower standalone-only coverage: ' + unit);
  }
  return errors;
}
