import fs from 'node:fs';
import nodeModule from 'node:module';
import path from 'node:path';
import { checkOptions, recognizedCommands } from './check-options.js';
import { nearestMatch } from './system/nearest-match.js';
import { captureCommandOutput, helpOptionNames } from './command-help.js';

// The baseline flags are stripped before parseArgs runs, so checkOptions does not list them.
const checkOptionNames = [...Object.keys(checkOptions), 'baseline', 'write-baseline'];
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

type CommandMain = (args: string[]) => Promise<number> | number;

// A checker's options come from its own help text: a subcommand's when the first argument names one.
async function explainCommandOption(typed: string, command: string, rest: readonly string[], main: CommandMain) {
  const subcommand = /^[a-z][a-z0-9-]*$/.test(rest[0] ?? '') ? rest[0] : undefined;
  const subcommandHelp = subcommand ? await captureCommandOutput(() => main([subcommand, '--help'])) : '';
  if (subcommand && subcommandHelp.includes(`loadwise ${command} ${subcommand} `))
    return explainUnknownOption(typed, helpOptionNames(subcommandHelp), `${command} ${subcommand}`);
  const help = await captureCommandOutput(() => main(['--help']));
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

async function commandMain(command: string | undefined): Promise<CommandMain | undefined> {
  if (command === 'perf') return (await import('../performance/cli.js')).main;
  if (command === 'rel') return (await import('../reliability/cli.js')).main;
  if (command === 'maint') return (await import('../maintainability/cli.js')).main;
  if (command === 'sec') return (await import('../security/cli.js')).main;
  if (command === 'a11y') return (await import('../accessibility/cli.js')).main;
  if (command === 'fix') return (await import('./fix.js')).runFix;
  return undefined;
}

// Load checker dependencies only after the CLI has handled usage and version requests.
export async function dispatch(args: readonly string[], checkUsage: string): Promise<number> {
  const [command, ...rest] = args;
  // The checker imports most of its modules before its main function can enable the cache.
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
    return await (await import('./check.js')).runCheck(command === 'check' ? rest : args, checkUsage);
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
