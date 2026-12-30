import { parseArgs } from 'node:util';
import type { ParseArgsOptionsConfig } from 'node:util';
import { extractBaselineFlags } from './reporting/baseline-flags.js';

export const checkOptions = {
  help: { type: 'boolean', short: 'h' },
  json: { type: 'boolean' },
  confidence: { type: 'boolean' },
  review: { type: 'boolean' },
  watch: { type: 'boolean' },
  format: { type: 'string' },
  online: { type: 'boolean' },
  'include-contextual': { type: 'boolean' },
  staged: { type: 'boolean' },
  uncommitted: { type: 'boolean' },
  'changed-since': { type: 'string' },
  'fail-on': { type: 'string' },
  'min-impact': { type: 'string' },
  only: { type: 'string' },
  skip: { type: 'string' },
  config: { type: 'string' },
  ignore: { type: 'string', multiple: true, default: [] },
  workspace: { type: 'string', multiple: true, default: [] },
  'report-unused-dismissals': { type: 'boolean' },
  'report-crashes': { type: 'boolean' },
  verbose: { type: 'boolean' },
  open: { type: 'boolean' },
  tui: { type: 'boolean' },
} satisfies ParseArgsOptionsConfig;

export const crashReportOption = '--report-crashes';

export const recognizedCommands = new Set([
  'check',
  'perf',
  'rel',
  'maint',
  'sec',
  'a11y',
  'fix',
  'explain',
  'report-fp',
  'baseline',
  'lsp',
  'editor',
  'agent',
  'completion',
  '--version',
  '-v',
  '--help',
  '-h',
]);

export function commandTag(rawCommand: string | undefined): string {
  return rawCommand && recognizedCommands.has(rawCommand) ? rawCommand : 'check';
}

function checkArguments(args: readonly string[]): readonly string[] | undefined {
  if (commandTag(args[0]) !== 'check') return;
  return args[0] === 'check' ? args.slice(1) : args;
}

function checkFlag(args: readonly string[], flag: 'help' | 'report-crashes'): boolean {
  const checkArgs = checkArguments(args);
  if (!checkArgs) return false;
  try {
    const { args: parsedArgs } = extractBaselineFlags(checkArgs);
    return parseArgs({ args: parsedArgs, allowPositionals: true, options: checkOptions }).values[flag] === true;
  } catch {
    // Let the check command report invalid or ambiguous arguments without opting in.
    return false;
  }
}

export function checkCrashFlag(args: readonly string[]): boolean {
  return args.includes(crashReportOption) && checkFlag(args, 'report-crashes');
}

export function checkHelpFlag(args: readonly string[]): boolean {
  return (args.includes('--help') || args.includes('-h')) && checkFlag(args, 'help');
}
