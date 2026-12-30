import fs from 'node:fs';
import nodeModule from 'node:module';
import path from 'node:path';
import { checkOptions, recognizedCommands } from './check-options.js';
import { nearestMatch } from './system/nearest-match.js';
import { captureCommandOutput, helpOptionNames } from './command-help.js';
import { checkerSubcommands } from './system/checker-subcommands.js';

// The baseline flags are stripped before parseArgs runs, so checkOptions does not list them.
const checkOptionNames = [...Object.keys(checkOptions), 'baseline', 'write-baseline'];
type CommandMain = (args: string[]) => Promise<number> | number;

const cacheableCheckers = new Set(['perf', 'rel', 'a11y', 'maint']);
const informationOptions = new Set(['--help', '-h', '--version', '-v']);
const unknownOptionMessage = /^Unknown option '--([^'=]+)/;

// A first argument is normally a project directory, so a missing one is reported as such, with the closest command named.
async function rejectMissingFirstArgument(argument: string | undefined): Promise<void> {
  if (!argument || argument.startsWith('-') || recognizedCommands.has(argument)) return;
  const resolved = path.resolve(argument);
  if (fs.statSync(resolved, { throwIfNoEntry: false })) return;
  const commandNames = [...recognizedCommands].filter((name) => !name.startsWith('-'));
  const suggestion = /[\\/]/.test(argument) ? undefined : nearestMatch(argument, commandNames);
  const { CliUsageError } = await import('./system/sentry.js');
  throw new CliUsageError(
    suggestion
      ? `No such project directory: ${argument}. Did you mean the "${suggestion}" command?`
      : `No such project directory: ${argument}`,
  );
}

function unknownOptionOf(error: unknown): string | undefined {
  return error instanceof Error ? unknownOptionMessage.exec(error.message)?.[1] : undefined;
}

// Replaces Node's parser text, which talks about "--" positionals, with a suggestion and a help pointer.
function explainUnknownOption(typed: string, optionNames: readonly string[], helpCommand: string): Error {
  const suggestion = nearestMatch(typed, optionNames);
  const didYouMean = suggestion ? ` Did you mean --${suggestion}?` : '';
  return new Error(`Unknown option --${typed}.${didYouMean} Run loadwise ${helpCommand} --help for the options.`);
}

const watchedCheckers = new Set(['perf', 'rel', 'a11y']);

async function checkerUsage(command: string): Promise<string | undefined> {
  if (command === 'perf') return (await import('./cli-arguments.js')).performanceUsage;
  if (command === 'rel') return (await import('./usage/reliability.js')).reliabilityUsage;
  if (command === 'maint') return (await import('./usage/maintainability.js')).maintainabilityUsage;
  if (command === 'sec') return (await import('./usage/security.js')).securityUsage;
  if (command === 'a11y') return (await import('./usage/accessibility.js')).accessibilityUsage;
  return undefined;
}

const removedEditorMessage =
  '`loadwise perf editor` was removed. Use the language server, `loadwise lsp`, in your editor.';

// A checker's options come from its own help text: a subcommand's when the first argument names one.
async function explainCommandOption(typed: string, command: string, rest: readonly string[], main: CommandMain) {
  const subcommand = /^[a-z][a-z0-9-]*$/.test(rest[0] ?? '') ? rest[0] : undefined;
  const subcommandHelp = subcommand ? await captureCommandOutput(() => main([subcommand, '--help'])) : '';
  if (subcommand && subcommandHelp.includes(`loadwise ${command} ${subcommand} `))
    return explainUnknownOption(typed, helpOptionNames(subcommandHelp), `${command} ${subcommand}`);
  const help = (await checkerUsage(command)) ?? (await captureCommandOutput(() => main(['--help'])));
  return explainUnknownOption(typed, helpOptionNames(help), command);
}

async function runExplained(command: string, rest: readonly string[], main: CommandMain): Promise<number> {
  try {
    return await main([...rest]);
  } catch (error) {
    const typed = unknownOptionOf(error);
    if (typed === undefined) throw error;
    throw await explainCommandOption(typed, command, rest, main);
  }
}

// `perf migrations` and `perf contracts` are the old names of the `rel` commands, which the Go engine answers.
async function runRenamedCommand(args: string[]): Promise<number> {
  console.error(`Note: \`loadwise perf ${args[0]}\` is now \`loadwise rel ${args[0]}\`.`);
  const [{ runGoCheck }, { engineCommand }] = await Promise.all([
    import('../../bin/go-check.js'),
    import('./system/go-binary.js'),
  ]);
  return runGoCheck(engineCommand(args));
}

// The commands of a checker that are not a source scan.
async function keptSubcommand(command: string, args: string[]): Promise<CommandMain | undefined> {
  const [subcommand] = args;
  const rest = args.slice(1);
  const name = `${command} ${subcommand}`;
  if (name === 'perf editor') {
    const { CliUsageError } = await import('./system/sentry.js');
    throw new CliUsageError(removedEditorMessage);
  }
  if (name === 'perf agent' || name === 'maint agent')
    return async () => (await import('./agent/agent-init.js')).runAgentCommand(rest);
  if (name === 'perf migrations' || name === 'perf contracts') return () => runRenamedCommand(args);
  if (name === 'perf db') return async () => (await import('../performance/db/cli.js')).run(rest);
  if (name === 'perf traces')
    return async () => (await import('../performance/evidence/commands.js')).checkTraces(rest);
  if (name === 'perf plan') return async () => (await import('../performance/evidence/commands.js')).checkPlan(rest);
  if (name === 'perf polyglot')
    return async () => (await import('../performance/polyglot-command.js')).runPolyglot(rest);
  if (name === 'rel polyglot')
    return async () => (await import('../performance/polyglot-command.js')).runPolyglot(rest, 'reliability');
  if (name === 'sec deps') return async () => (await import('../security/deps/cli.js')).main(rest);
  if (name === 'sec polyglot')
    return async () => (await import('../security/polyglot-command.js')).runSecurityPolyglot(rest);
  return undefined;
}

async function commandMain(command: string | undefined): Promise<CommandMain | undefined> {
  if (command === 'fix') return (await import('./fix.js')).runFix;
  if (command === undefined || !checkerSubcommands.has(command)) return undefined;
  return async (args) => {
    const kept = await keptSubcommand(command, args);
    if (kept) return kept(args);
    // The engine runs every scan of a checker on its own (bin/go-check.ts), so what is left is a watch.
    if (watchedCheckers.has(command)) {
      const { isWatchedCommand, runSourceWatch } = await import('./source-watch-command.js');
      if (isWatchedCommand(command)) return runSourceWatch(command, args);
    }
    const { CliUsageError } = await import('./system/sentry.js');
    throw new CliUsageError(`loadwise ${command} has no --watch.`);
  };
}

// The engine runs every other check on its own (bin/go-check.ts).
async function watchCheckCommand(args: string[]): Promise<number> {
  const { parseCheckArgs } = await import('./check-args.js');
  const options = parseCheckArgs(args);
  if (options.values.tui) return (await import('./tui/check-tui.js')).runCheckTui(args, options);
  return (await import('./check-watch-command.js')).runWatchedCheck(args, options);
}

// Load command dependencies only after the CLI has handled usage and version requests.
export async function dispatch(args: readonly string[]): Promise<number> {
  const [command, ...rest] = args;
  // A command imports most of its modules before its main function can enable the cache.
  if (
    cacheableCheckers.has(command) &&
    !rest.some((option) => informationOptions.has(option)) &&
    process.env.NODE_DISABLE_COMPILE_CACHE !== '1' &&
    !nodeModule.getCompileCacheDir?.()
  ) {
    nodeModule.enableCompileCache?.();
  }
  if (rest.includes('--fix')) {
    const code = await (await import('./fix/checker-fix.js')).runCheckerFix(command, rest);
    if (code !== undefined) return code;
  }
  const main = await commandMain(command);
  if (main) return runExplained(command, rest, main);
  await rejectMissingFirstArgument(command);
  try {
    return await watchCheckCommand(command === 'check' ? rest : [...args]);
  } catch (error) {
    const typed = unknownOptionOf(error);
    if (typed === undefined) throw error;
    const { fixUsage } = await import('./fix/fix-usage.js');
    if (helpOptionNames(fixUsage).includes(typed)) {
      throw new Error(`Unknown option --${typed} for check. Run loadwise fix --help for preview and edit options.`);
    }
    throw explainUnknownOption(typed, checkOptionNames, 'check');
  }
}
