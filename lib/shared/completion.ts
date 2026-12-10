import { spawnSync } from 'node:child_process';
import { accessibilityUsage } from '../accessibility/usage.js';
import { performanceUsage } from '../performance/cli/cli-arguments.js';
import { reliabilityUsage } from '../reliability/usage.js';
import { cliEntryPath } from './package-root.js';
import { pillars } from './reporting/pillars.js';
import { childHeapFlags } from './system/heap-limit.js';
import { bashCompletion, powershellCompletion } from './completion-shells.js';
import type { CompletionModel, CompletionScope } from './types/completion.js';

const shells = ['bash', 'powershell'] as const;
const usage = 'Usage: loadwise completion <bash|powershell>\nPrint a completion script for the current shell session.';
const helpFlags = ['--help', '-h'];
const helpTimeoutMilliseconds = 15000;
const sourceCheckerHelp = new Map([
  ['a11y', accessibilityUsage],
  ['perf', performanceUsage],
  ['rel', reliabilityUsage],
]);
const subcommandParents = new Set(['perf', 'rel', 'maint', 'sec', 'agent', 'editor']);
const optionPattern =
  /(?:^|[\s[|,(])(--[a-z][a-z0-9-]*|-[a-z])(?:[ =]+(<[^>]+>|\[(?!-)[^\]]+\]|[A-Z][A-Z_0-9-]+\b|[a-z][a-z0-9.-]*\.json\b))?/g;

function readHelp(command: readonly string[]): string {
  if (command[0] === 'lsp') return 'Usage: loadwise lsp [--stdio]';
  // These usage modules are cheap to import and already provide the CLI text.
  const known = command.length === 1 ? sourceCheckerHelp.get(command[0]) : undefined;
  if (known !== undefined) return known;
  const result = spawnSync(process.execPath, [...childHeapFlags(), cliEntryPath, ...command, '--help'], {
    encoding: 'utf8',
    windowsHide: true,
    timeout: helpTimeoutMilliseconds,
    env: { ...process.env, LOADWISE_AGENT: '0', LOADWISE_CRASH_REPORTS: '0', LOADWISE_SENTRY_DSN: '' },
  });
  return result.status === 0 ? result.stdout : '';
}

function optionLines(help: string, command: string) {
  const usagePrefix = 'loadwise ' + command + ' ';
  return help.split(/\r?\n/).flatMap((line) => {
    const trimmed = line.trimStart();
    if (trimmed.startsWith('-')) {
      const columns = trimmed.split(/\s{2,}/);
      const end = columns.findIndex((column) => !column.startsWith('-'));
      return end < 0 ? columns : columns.slice(0, end);
    }
    const usageLine = trimmed.replace(/^Usage:\s*/, '');
    if (!usageLine.startsWith(usagePrefix)) return [];
    const after = usageLine.slice(usagePrefix.length);
    return /^[<[-]/.test(after) ? [after] : [];
  });
}

function scopeFromHelp(command: string, help: string, subcommands: readonly string[] = []): CompletionScope {
  const options = new Set<string>(command === 'lsp' ? [] : helpFlags);
  const paths = new Set<string>();
  for (const line of optionLines(help, command)) {
    for (const [, option, value] of line.matchAll(optionPattern)) {
      options.add(option);
      if (value && /file|path|directory|project|\.json/i.test(value)) paths.add(option);
    }
  }
  const signature = optionLines(help, command).filter((line) => line.startsWith('[') || line.startsWith('<'));
  const operands = signature.some((line) => line.startsWith('[directory]'))
    ? 'directory'
    : signature.some((line) => /^(?:<files?\b|<paths?\b|<[\w.-]+\.json|\[-p <project>)/.test(line))
      ? 'file'
      : '';
  const checkerOptions = command === 'check' ? ['--only', '--skip'] : command === 'fix' ? ['--only'] : [];
  return {
    options: [...options].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0)),
    paths: [...paths].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0)),
    subcommands,
    operands,
    checkerOptions,
    positionalCheckers: command === 'fix' || command === 'agent history',
  };
}

function discoverSubcommands(command: string, help: string): string[] {
  if (!subcommandParents.has(command)) return [];
  const layout = new RegExp(`^\\s*(?:Usage:\\s*)?loadwise ${command} ([a-z][a-z0-9-]*)(?=\\s|$)`, 'gm');
  return [...new Set([...help.matchAll(layout)].map((match) => match[1]))].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
}

function runCompletion(
  args: readonly string[],
  recognized: ReadonlySet<string>,
  checkUsage: string,
  crashFlag: string,
): number {
  if (args.length === 1 && helpFlags.includes(args[0])) {
    console.log(usage);
    return 0;
  }
  const [shell] = args;
  if (args.length !== 1 || !shells.some((supported) => supported === shell)) throw new Error(usage);
  const commands = [...recognized]
    .filter((command) => /^[a-z][a-z0-9-]*$/.test(command))
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  const check = scopeFromHelp('check', checkUsage);
  const rootOptions = [...recognized].filter((option) => option.startsWith('-'));
  const scopes: Record<string, CompletionScope> = {
    '': {
      ...check,
      options: [...new Set([...rootOptions, crashFlag, ...check.options])].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0)),
      subcommands: commands,
    },
    check,
  };
  for (const command of commands.filter((name) => name !== 'check')) {
    const help = command === 'completion' ? usage : readHelp([command]);
    const subcommands = discoverSubcommands(command, help);
    const scope = scopeFromHelp(command, help, subcommands);
    scopes[command] = command === 'fix' ? { ...scope, operands: 'directory' } : scope;
    for (const child of subcommands) {
      const fullName = `${command} ${child}`;
      const childHelp = readHelp([command, child]);
      if (childHelp) scopes[fullName] = scopeFromHelp(fullName, childHelp);
    }
  }
  scopes.completion = { ...scopes.completion, subcommands: shells };
  const model: CompletionModel = {
    commands,
    scopes,
    checkers: pillars.flatMap(({ name, jsonKey }) => [name, jsonKey]),
    crashFlag,
  };
  console.log(shell === 'bash' ? bashCompletion(model) : powershellCompletion(model));
  return 0;
}

export { runCompletion };
