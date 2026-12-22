import fs from 'node:fs';
import nodeModule from 'node:module';
import path from 'node:path';
import { checkOptions, recognizedCommands } from './check-options.js';
import { nearestMatch } from './system/nearest-match.js';
import { captureCommandOutput, helpOptionNames } from './command-help.js';
import { parseCheckArgs } from './check-args.js';
import { performanceUsage } from './cli-arguments.js';
import { accessibilityUsage } from './usage/accessibility.js';
import { maintainabilityUsage } from './usage/maintainability.js';
import { reliabilityUsage } from './usage/reliability.js';
import { securityUsage } from './usage/security.js';
import { checkerMain, runNodeCheck, type CheckerMain as CommandMain } from './js-engine-fallback.js';
import { isWatchScan } from './source-watch.js';
import { isWatchedCommand, runSourceWatch } from './source-watch-command.js';
import { cliEntryPath } from './package-root.js';
import { goEngineSelected } from './system/go-binary.js';
import { CliUsageError } from './system/sentry.js';
import { fallbackExitCode, goCheck, runGoCheck } from '../../bin/go-check.js';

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

const checkerUsages: Readonly<Record<string, string>> = {
  perf: performanceUsage,
  rel: reliabilityUsage,
  maint: maintainabilityUsage,
  sec: securityUsage,
  a11y: accessibilityUsage,
};

const removedEditorMessage =
  '`loadwise perf editor` was removed. Use the language server, `loadwise lsp`, in your editor.';

// A checker's options come from its own help text: a subcommand's when the first argument names one.
async function explainCommandOption(typed: string, command: string, rest: readonly string[], main: CommandMain) {
  const subcommand = /^[a-z][a-z0-9-]*$/.test(rest[0] ?? '') ? rest[0] : undefined;
  const subcommandHelp = subcommand ? await captureCommandOutput(() => main([subcommand, '--help'])) : '';
  if (subcommand && subcommandHelp.includes(`loadwise ${command} ${subcommand} `))
    return explainUnknownOption(typed, helpOptionNames(subcommandHelp), `${command} ${subcommand}`);
  const help = checkerUsages[command] ?? (await captureCommandOutput(() => main(['--help'])));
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
  const goArguments = ['rel', ...args];
  const check = goCheck(goArguments, process.env, path.dirname(cliEntryPath), process.cwd());
  const code = check ? await runGoCheck(check) : fallbackExitCode;
  if (code !== fallbackExitCode) return code;
  const main = await checkerMain('rel');
  return main(args);
}

// The commands of a checker that are not a source scan and stay in TypeScript, as the checker CLIs run them.
async function keptSubcommand(command: string, args: string[]): Promise<CommandMain | undefined> {
  const [subcommand] = args;
  const rest = args.slice(1);
  const name = `${command} ${subcommand}`;
  if (name === 'perf editor') throw new CliUsageError(removedEditorMessage);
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

// `--watch` of a source checker on the Go engine. The TypeScript engine's watch, and the scans a watch starts in
// Node, are the fallback's.
function watchesOnGoEngine(command: string, args: readonly string[]): command is 'perf' | 'rel' | 'a11y' {
  if (!isWatchedCommand(command) || isWatchScan() || !goEngineSelected()) return false;
  const endOfOptions = args.indexOf('--');
  const options = endOfOptions === -1 ? args : args.slice(0, endOfOptions);
  const namesOtherEngine = options.some(
    (option, index) =>
      option === '--native' ||
      /^--engine=(?:js|native)$/.test(option) ||
      (option === '--engine' && ['js', 'native'].includes(options[index + 1])),
  );
  return options.includes('--watch') && !namesOtherEngine;
}

async function commandMain(command: string | undefined): Promise<CommandMain | undefined> {
  if (command === 'fix') return (await import('./fix.js')).runFix;
  if (command === undefined || !Object.hasOwn(checkerUsages, command)) return undefined;
  return async (args) => {
    const kept = await keptSubcommand(command, args);
    if (kept) return kept(args);
    if (watchesOnGoEngine(command, args)) return runSourceWatch(command, args);
    const main = await checkerMain(command);
    return main(args);
  };
}

async function runCheckCommand(args: string[], checkUsage: string): Promise<number> {
  const endOfOptions = args.indexOf('--');
  const watchFlag = args.indexOf('--watch');
  if (watchFlag !== -1 && (endOfOptions === -1 || watchFlag < endOfOptions)) {
    const options = parseCheckArgs(args);
    if (options.values.watch && !options.values.help) {
      return (await import('./check-watch-command.js')).runWatchedCheck(args, options);
    }
  }
  return runNodeCheck(args, checkUsage);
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
    return await runCheckCommand(command === 'check' ? rest : [...args], checkUsage);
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
