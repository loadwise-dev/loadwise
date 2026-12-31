// `loadwise baseline prune`: drops baseline rows whose findings no longer occur, so the file shrinks as code is fixed.
import { parseCheckArgs, requireFullScan } from './check-args.js';
import { parsedReport, requireCompleteRun, sourceCoverageGap } from './reporting/check-runs.js';
import { printEngineNotes, startEngine, type EngineRuns } from './fix/fix-scan.js';
import { incompleteDependencyCoverage } from '../security/deps/scan.js';
import { pruneBaseline } from './reporting/baseline.js';
import { CliUsageError } from './system/sentry.js';
import { isRecord } from './system/is-record.js';
import { parseEngineJson } from './system/parse-engine-json.js';
import type { CheckerReport } from './types/checker-run.js';
import { terminalSafe } from './system/terminal-safe.js';
import path from 'node:path';

const baselineUsage = `Usage: loadwise baseline prune [directory] [options]

Remove baseline entries that no longer match a finding. A recorded count shrinks to the findings that remain.
Run it from a full scan with the settings the baseline was written with.

Options
  --baseline <file>                 Baseline file (default: loadwise-baseline.json in the project)
  --dry-run                         Show what would be removed and leave the file unchanged
  --only <checkers> | --skip <checkers>
  --config <file>                   Use a different Loadwise configuration
  --online                          Include dependency advisories; match how the baseline was written`;

type CheckOptions = ReturnType<typeof parseCheckArgs>;

interface PruneArguments {
  dryRun: boolean;
  help: boolean;
  file: string | undefined;
  scanArgs: string[];
}

// The scan options are the check command's own, so only the prune flags are taken out here.
function parsePruneArguments(args: readonly string[]): PruneArguments {
  const parsed: PruneArguments = { dryRun: false, help: false, file: undefined, scanArgs: [] };
  const endOfOptions = args.indexOf('--');
  for (let index = 0; index < args.length; index++) {
    const argument = args[index];
    if (endOfOptions !== -1 && index >= endOfOptions) parsed.scanArgs.push(argument);
    else if (argument === '--dry-run') parsed.dryRun = true;
    else if (argument === '--help' || argument === '-h') parsed.help = true;
    else if (argument === '--baseline' || argument.startsWith('--baseline=')) {
      const file = argument === '--baseline' ? args[++index] : argument.slice('--baseline='.length);
      if (!file || file.startsWith('-')) throw new CliUsageError('--baseline requires a file path.');
      parsed.file = file;
    } else parsed.scanArgs.push(argument);
  }
  return parsed;
}

// Options that only change how `check` prints or records its result, which the scan for a prune does not do.
const outputFlags = new Set(['--json', '--review', '--confidence', '--report-unused-dismissals']);

function scanFlags(args: readonly string[]): string[] {
  const endOfOptions = args.indexOf('--');
  return args.filter((argument, index) => {
    if (endOfOptions !== -1 && index >= endOfOptions) return true;
    return (
      !outputFlags.has(argument) &&
      argument !== '--format' &&
      !argument.startsWith('--format=') &&
      args[index - 1] !== '--format'
    );
  });
}

// Hidden contextual findings stay in the comparison, so a baseline that recorded them keeps those rows.
async function scanWithEngine(options: CheckOptions, args: readonly string[]) {
  const { code, stdout, stderr } = await startEngine([
    'check',
    '--runs',
    '--json',
    '--include-contextual',
    ...scanFlags(args),
  ]);
  if (code !== 0) throw new CliUsageError(stderr.replace(/\r?\n$/, ''));
  const report = parseEngineJson<EngineRuns>(stdout, 'the baseline scan');
  printEngineNotes(report);
  return options.selected.map(({ name }) => report.runs.find(({ checker }) => checker === name));
}

// Dependency rows of identities an online scan could not check would look stale.
function dependencyCoverageGap({ dependencyCoverage, scannedPackages }: CheckerReport): string | undefined {
  if (!isRecord(dependencyCoverage) || typeof dependencyCoverage.skippedIdentities !== 'number') return;
  return incompleteDependencyCoverage(
    {
      dependencyCoverage: {
        lockfile: String(dependencyCoverage.lockfile),
        manager: String(dependencyCoverage.manager),
        skippedIdentities: dependencyCoverage.skippedIdentities,
      },
      ...(typeof scannedPackages === 'number' && { scannedPackages }),
    },
    true,
  );
}

function summary(dryRun: boolean, file: string, { entries, findings }: { entries: number; findings: number }): string {
  const target = terminalSafe(path.relative(process.cwd(), file) || file);
  if (!findings) return `No stale entries in ${target}.`;
  const noun = findings === 1 ? 'finding' : 'findings';
  const rows = entries === 1 ? 'entry' : 'entries';
  return `${dryRun ? 'Would remove' : 'Removed'} ${findings} stale baseline ${noun} (${entries} ${rows}) from ${target}.`;
}

async function runBaseline(args: readonly string[]): Promise<number> {
  const [subcommand, ...rest] = args;
  if (subcommand === '--help' || subcommand === '-h' || subcommand === undefined) {
    console.log(baselineUsage);
    return subcommand === undefined ? 2 : 0;
  }
  if (subcommand !== 'prune')
    throw new CliUsageError(`Unknown baseline command "${subcommand}". Use: loadwise baseline prune.`);
  const { dryRun, help, file, scanArgs } = parsePruneArguments(rest);
  if (help) {
    console.log(baselineUsage);
    return 0;
  }
  const options = parseCheckArgs(scanArgs);
  const { values, directory, selected } = options;
  requireFullScan(values, 'baseline prune');
  // An ignored rule or a write-baseline would make live entries look stale.
  if (values.ignore.length || options.baselineOptions.baseline || options.baselineOptions.writeBaseline)
    throw new CliUsageError(
      'baseline prune takes no --ignore, --write-baseline; name the file with --baseline <file>.',
    );
  // A scan that exits cleanly can still leave sources or dependency identities unchecked; their entries would look
  // stale, so every report is validated before anything is written.
  const sourceGap = sourceCoverageGap(options);
  if (sourceGap) throw new Error(`Cannot prune the baseline because ${sourceGap}. No baseline entries were removed.`);
  const runs = await scanWithEngine(options, scanArgs);
  const reports = selected.map((pillar, index) => {
    requireCompleteRun(runs[index], pillar.title, 'No baseline entries were removed.');
    const report = runs[index]?.notApplicable ? undefined : parsedReport(runs[index]);
    if (!report && !runs[index]?.notApplicable)
      throw new Error(`Cannot prune the baseline: the ${pillar.title} checker produced no report.`);
    const dependencyGap = report && dependencyCoverageGap(report);
    if (dependencyGap)
      throw new Error(`Cannot prune the baseline because ${dependencyGap}. No baseline entries were removed.`);
    return report;
  });
  // Every checker reads the same baseline file, so one problem with it must print once.
  const failures = new Set<string>();
  selected.forEach((pillar, index) => {
    const report = reports[index];
    if (!report) return;
    const root = pillar.findingRoot(directory);
    const skippedFiles = Array.isArray(report.skippedFiles) ? report.skippedFiles : [];
    try {
      const result = pruneBaseline({
        file,
        pillar: pillar.jsonKey,
        findings: report.findings,
        skippedFiles,
        projectRoot: directory,
        absoluteFileOf: (finding) => path.resolve(root, finding.file ?? ''),
        idRoot: root,
        scannedDirectory: path.resolve(directory),
        dryRun,
      });
      console.log(`${pillar.title}: ${summary(dryRun, result.file, result)}`);
    } catch (error) {
      failures.add(error instanceof Error ? error.message : String(error));
    }
  });
  for (const failure of failures) console.error(terminalSafe(failure));
  return failures.size ? 2 : 0;
}

export { baselineUsage, parsePruneArguments, runBaseline };
