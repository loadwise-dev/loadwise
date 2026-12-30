import { accessibilityUsage } from './usage/accessibility.js';
import { performanceUsage } from './cli-arguments.js';
import { reliabilityUsage } from './usage/reliability.js';
import { maintainabilityUsage } from './usage/maintainability.js';
import { securityUsage, specializedUsage } from './usage/security.js';
import { contractsUsage } from './usage/contracts.js';
import { migrationsUsage } from './usage/migrations.js';
import { baselineUsage } from './baseline-command.js';
import { captureCommandOutput } from './command-help.js';
import { pillars } from './reporting/pillars.js';
import { bashCompletion, fishCompletion, powershellCompletion, zshCompletion } from './completion-shells.js';
import type { CompletionModel, CompletionScope } from './types/completion.js';

const shellGenerators = new Map<string, (model: CompletionModel) => string>([
  ['bash', bashCompletion],
  ['zsh', zshCompletion],
  ['fish', fishCompletion],
  ['powershell', powershellCompletion],
]);
const shells = [...shellGenerators.keys()];
const usage = `Usage: loadwise completion <${shells.join('|')}>\nPrint a completion script for the current shell session.`;
const helpFlags = ['--help', '-h'];
const usageByCommand = new Map([
  ['a11y', accessibilityUsage],
  ['perf', performanceUsage],
  ['rel', reliabilityUsage],
  ['maint', maintainabilityUsage],
  ['sec', securityUsage],
  // The Go engine answers these, so no checker is loaded for their text.
  ['perf plan', 'Usage: loadwise perf plan <explain.json> [--json]'],
  ['perf traces', 'Usage: loadwise perf traces <trace.json> [--threshold <count>] [--json]'],
  ['rel contracts', contractsUsage],
  ['rel migrations', migrationsUsage],
  ['sec dockerfile', specializedUsage('dockerfile')],
  ['baseline', baselineUsage],
  ['baseline prune', baselineUsage],
]);
const subcommandParents = new Set(['perf', 'rel', 'maint', 'sec', 'agent', 'agent verdicts', 'editor', 'baseline']);
// "[directory]" is always the project operand, never an option value, even right after a boolean option.
const optionPattern =
  /(?:^|[\s[|,(])(--[a-z][a-z0-9-]*|-[a-z])(?:[ =]+(<[^>]+>|\[(?!-|directory\])[^\]]+\]|[A-Z][A-Z_0-9-]+\b|[a-z][a-z0-9.-]*\.json\b))?/g;
const directoryOperand = /(?:^|\s)\[directory\]/;

// The entry points bin/loadwise.ts routes these commands to. `check`, `lsp` and `completion` print text this module
// already has.
async function runCommand(args: readonly string[]): Promise<number> {
  const [command, ...rest] = args;
  if (command === 'explain') return (await import('./explain.js')).runExplain(rest);
  if (command === 'report-fp') return (await import('./report-fp.js')).runReportFp(rest);
  if (command === 'editor') return (await import('../editor/setup.js')).runEditor(rest);
  if (command === 'agent') return (await import('./agent/agent-init.js')).runAgentCommand(rest);
  return (await import('./cli-dispatch.js')).dispatch(args);
}

async function readHelp(command: readonly string[]): Promise<string> {
  if (command[0] === 'lsp') return 'Usage: loadwise lsp [--stdio]';
  // These usage modules are cheap to import and already provide the CLI text.
  const known = usageByCommand.get(command.join(' '));
  if (known !== undefined) return known;
  return captureCommandOutput(() => runCommand([...command, '--help']));
}

function optionLines(help: string, command: string) {
  const usagePrefix = 'loadwise ' + command + ' ';
  // A long usage line wraps onto indented lines that start with "[".
  let afterUsage = false;
  return help.split(/\r?\n/).flatMap((line) => {
    const trimmed = line.trimStart();
    const continuesUsage = afterUsage && trimmed !== line && trimmed.startsWith('[');
    afterUsage = continuesUsage;
    if (continuesUsage) return [trimmed];
    if (trimmed !== line && trimmed.startsWith('-')) {
      const columns = trimmed.split(/\s{2,}/);
      const end = columns.findIndex((column) => !column.startsWith('-'));
      return end < 0 ? columns : columns.slice(0, end);
    }
    const usageLine = trimmed.replace(/^Usage:\s*/, '');
    if (!usageLine.startsWith(usagePrefix)) return [];
    afterUsage = true;
    const after = usageLine.slice(usagePrefix.length);
    return /^[<[-]/.test(after) ? [after] : [];
  });
}

function scopeFromHelp(command: string, help: string, subcommands: readonly string[] = []): CompletionScope {
  const options = new Set<string>(command === 'lsp' ? [] : helpFlags);
  const paths = new Set<string>();
  const lines = optionLines(help, command);
  for (const line of lines) {
    for (const [, option, value] of line.matchAll(optionPattern)) {
      options.add(option);
      if (value && /file|path|directory|project|\.json/i.test(value)) paths.add(option);
    }
  }
  const signature = lines.filter((line) => line.startsWith('[') || line.startsWith('<'));
  const operands = lines.some((line) => directoryOperand.test(line))
    ? 'directory'
    : command === 'agent verify' ||
        signature.some((line) => /^(?:<files?\b|<paths?\b|<[\w.-]+\.json|\[-p <project>)/.test(line))
      ? 'file'
      : '';
  const checkerOptions = ['--checker', '--checkers'].filter((option) => options.has(option));
  if (command === 'check' || command === 'baseline prune') checkerOptions.push('--only', '--skip');
  else if (command === 'fix' || command === 'agent triage') checkerOptions.push('--only');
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

async function runCompletion(
  args: readonly string[],
  recognized: ReadonlySet<string>,
  checkUsage: string,
  crashFlag: string,
): Promise<number> {
  if (args.length === 1 && helpFlags.includes(args[0])) {
    console.log(usage);
    return 0;
  }
  const generate = args.length === 1 ? shellGenerators.get(args[0]) : undefined;
  if (!generate) throw new Error(usage);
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
    const help = command === 'completion' ? usage : await readHelp([command]);
    const subcommands = discoverSubcommands(command, help);
    const scope = scopeFromHelp(command, help, subcommands);
    scopes[command] = command === 'fix' ? { ...scope, operands: 'directory' } : scope;
    for (const child of subcommands) {
      const fullName = `${command} ${child}`;
      const childHelp = await readHelp([command, child]);
      if (childHelp) scopes[fullName] = buildChildScope(fullName, childHelp);
    }
  }
  scopes.completion = { ...scopes.completion, subcommands: shells };
  const model: CompletionModel = {
    commands,
    scopes,
    checkers: pillars.flatMap(({ name, jsonKey }) => [name, jsonKey]),
    crashFlag,
  };
  console.log(generate(model));
  return 0;
}

function buildChildScope(fullName: string, childHelp: string): CompletionScope {
  const nested = discoverSubcommands(fullName, childHelp);
  const childScope = scopeFromHelp(fullName, childHelp, nested);
  if (!nested.length) return childScope;
  const nestedOptions = new Set(childScope.options);
  for (const grandchild of nested) {
    for (const option of scopeFromHelp(`${fullName} ${grandchild}`, childHelp).options) nestedOptions.add(option);
  }
  childScope.options = [...nestedOptions].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  return childScope;
}

export { runCompletion };
