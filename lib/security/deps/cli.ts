// `loadwise sec deps`: known-vulnerability check of the lockfile against the OSV database. Network
// access is opt-in.
import fs from 'node:fs';
import path from 'node:path';
import { parseArgs, type ParseArgsOptionsConfig } from 'node:util';
import { scanDependencies, hasLockfile } from './scan.js';
import { extractBaselineFlags } from '../../shared/reporting/baseline.js';
import { loadSettings } from '../../shared/config.js';
import { parseMinImpact } from '../../shared/reporting/impact-levels.js';
import type { VulnerabilityLookupOptions } from '../types/osv-vulnerability.js';
import { printResult } from '../../shared/reporting/source-report.js';

const usage = `Usage:
  loadwise sec deps --online [directory] [--format text|json] [--json] [--all-findings] [--ignore rule-id] [--fail-on all|contract] [--min-impact low|medium|high|critical] [--baseline [file] | --write-baseline [file]]

Looks for npm-shrinkwrap.json, package-lock.json, pnpm-lock.yaml or yarn.lock at or above the directory (default: the current folder). If none exists, it uses the nearest deno.lock, bun.lock or Cargo.lock.
--online is required: it sends package names, ecosystems and versions to the OSV vulnerability database (api.osv.dev, which includes the GitHub Advisory Database). Answers are cached for 24 hours in the loadwise folder of the OS cache directory.
Development-only dependencies are contextual and reported with --all-findings (alias --include-contextual).
If all identities are skipped, the scan exits 2 and keeps its report. Baseline writes also require checking every identity in the selected inventory.
Exit codes: 0 passed, 1 findings, 2 invalid input, network failure or incomplete inventory coverage.`;

const options = {
  help: { type: 'boolean', short: 'h' },
  online: { type: 'boolean' },
  format: { type: 'string' },
  json: { type: 'boolean' },
  'include-contextual': { type: 'boolean', default: false },
  ignore: { type: 'string', multiple: true, default: new Array<string>() },
  'fail-on': { type: 'string', default: 'all' },
  'loadwise-config': { type: 'string' },
  'min-impact': { type: 'string' },
} as const satisfies ParseArgsOptionsConfig;

const offlineNote = 'Note: dependency vulnerability checks need --online; skipped them.';

// Prints the one-line note when a lockfile exists but the network check was not requested.
function noteOffline(directory: string) {
  if (hasLockfile(directory)) console.error(offlineNote);
}

function parseDepsArgs(args: readonly string[]) {
  const { values, positionals } = parseArgs({ args, allowPositionals: true, options });
  if (positionals.length > 1) throw new Error('sec deps accepts at most one directory.');
  if (values.format !== undefined && !['text', 'json'].includes(values.format)) {
    throw new Error('--format must be text or json.');
  }
  if (values.format === 'json') values.json = true;
  if (!['all', 'contract'].includes(values['fail-on'])) throw new Error('--fail-on must be all or contract.');
  const directory = path.resolve(positionals[0] ?? '.');
  if (!fs.statSync(directory, { throwIfNoEntry: false })?.isDirectory())
    throw new Error('Expected a project directory.');
  return { values, directory };
}

async function main(args: readonly string[], scanOptions?: VulnerabilityLookupOptions) {
  const { args: depsArgs, ...baselineOptions } = extractBaselineFlags(args);
  const { values, directory } = parseDepsArgs(depsArgs);
  if (values.help) {
    console.log(usage);
    return 0;
  }
  if (!values.online) {
    console.error(offlineNote);
    return 0;
  }
  parseMinImpact(values['min-impact']);
  const settings = loadSettings({ directory, explicit: values['loadwise-config'], ignore: values.ignore });
  const result = await scanDependencies(directory, scanOptions);
  const pillar = { command: 'sec deps', contractRules: new Set<string>() };
  return printResult(
    result,
    {
      ...values,
      baselineOptions: { ...baselineOptions, partialScan: true },
      project: directory,
      projectDirectory: directory,
      settings,
    },
    pillar,
  );
}

export { main, noteOffline };
