// `loadwise perf|rel|maint|sec|a11y --fix`: the Go engine scans and builds the edits (standalone_fix.go of
// engine/internal/checkrun), and the apply loops here ask, write and report.
import path from 'node:path';
import { checkerSubcommands } from '../system/checker-subcommands.js';
import { parseEngineJson } from '../system/parse-engine-json.js';
import type { Finding, SkippedFile } from '../types.js';
import { fixPresentation } from './fix-presentation.js';
import { sourceHistoryProject } from './fix-history.js';
import { requireSafeTuiFixes, startEngine } from './fix-scan.js';

/** The options of the command line, as the engine read them. */
interface FixOptions {
  only: string[];
  yes: boolean;
  json: boolean;
  noChangedFiles: boolean;
  'no-comments': boolean;
  'no-format': boolean;
  staged: boolean;
  'changed-since'?: string;
  workspace: string[];
  files: string[];
}

interface FixScan {
  options: FixOptions;
  /** The `-p` or workspace folder of a source checker, undefined without one; the scanned folder of `maint`. */
  project?: string;
  directory: string;
  incomplete: string;
  movedIds: string[];
  skippedFiles?: SkippedFile[];
  findings: Finding[];
}

type Command = 'perf' | 'rel' | 'maint' | 'sec' | 'a11y';

const fixScanPrefix = '{"fixScan":';
const invalidInputCode = 2;

function isCheckerFix(command: string | undefined, args: readonly string[]): command is Command {
  const subcommands = checkerSubcommands.get(command ?? '');
  if (!subcommands || subcommands.has(args[0] ?? '')) return false;
  const endOfOptions = args.indexOf('--');
  return (endOfOptions === -1 ? args : args.slice(0, endOfOptions)).includes('--fix');
}

async function applyMaintainabilityScan({ options, project, findings }: FixScan & { project: string }) {
  const { applyChosenFixes, applyFixes } = await import('./checker-fix-maint.js');
  const { only, json } = options;
  if (options.noChangedFiles) return applyChosenFixes(findings, only, project, { json });
  const fixOptions = {
    scope: {
      directory: project,
      workspace: options.workspace,
      staged: options.staged,
      ref: options['changed-since'],
    },
    ...fixPresentation(options),
  };
  return only.length
    ? applyChosenFixes(findings, only, project, { json, ...fixOptions })
    : applyFixes(findings, project, { all: options.yes, ...fixOptions });
}

async function applySourceScan(checker: Command, scan: FixScan): Promise<number> {
  const { options, project, directory, incomplete, movedIds, skippedFiles, findings } = scan;
  const apply = await import('./checker-fix-source.js');
  if (incomplete) return apply.refuseIncompleteSecurityFix(incomplete);
  const historyProject = sourceHistoryProject(directory, options.files);
  const named = options.files.length ? options.files : ['.'];
  const fixOptions = {
    checker,
    project: historyProject,
    roots: project ? [project] : named,
    ...fixPresentation(options),
  };
  apply.noteMovedReliabilityIds(movedIds);
  if (options.only.length) {
    return apply.applyChosenFixes(findings, options.only, {
      json: options.json,
      ...(checker === 'sec' && { skippedFiles }),
      ...fixOptions,
    });
  }
  const { applicable, withheld } =
    checker === 'sec' ? apply.splitValidationReview(findings, options.yes) : { applicable: findings, withheld: [] };
  return apply.applyFixes(applicable, { all: options.yes, withheld, ...fixOptions });
}

/** Runs a checker's `--fix` with the Go engine's scan. Resolves to undefined when this is not one. */
async function runCheckerFix(command: string | undefined, args: readonly string[]): Promise<number | undefined> {
  if (!isCheckerFix(command, args)) return undefined;
  const { code, stdout, stderr } = await startEngine(['checker', command, ...args], {
    LOADWISE_FIX_SCAN: '1',
  });
  if (!stdout.startsWith(fixScanPrefix)) {
    // A command line error, a failed scan or the usage text, printed as the checker prints it.
    process.stdout.write(stdout);
    process.stderr.write(stderr);
    return code;
  }
  process.stderr.write(stderr);
  const { fixScan } = parseEngineJson<{ fixScan: FixScan }>(stdout, `${command} --fix`);
  requireSafeTuiFixes(fixScan.findings, fixScan.options.only);
  const exitCode =
    command === 'maint'
      ? await applyMaintainabilityScan({ ...fixScan, project: fixScan.project ?? path.resolve('.') })
      : await applySourceScan(command, fixScan);
  // A refused security fix exits with its own code, and so does a scan that skipped files.
  return fixScan.skippedFiles?.length ? invalidInputCode : exitCode;
}

export { runCheckerFix };
