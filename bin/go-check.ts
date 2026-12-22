// `loadwise check`, with or without the word, the standalone checkers, `rel contracts`, `rel migrations` and
// `sec dockerfile` run as one Go process, before the CLI loads any command. Only node: built-ins and small modules are
// imported here, so a scan starts without the rest of the CLI.
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { recognizedCommands } from '../lib/shared/check-options.js';
import { findAstGrepBinary } from '../lib/shared/system/ast-grep-binary.js';
import { checkerSubcommands } from '../lib/shared/system/checker-subcommands.js';
import { childEnvironment } from '../lib/shared/system/child-environment.js';
import { resolveEngineBinary } from '../lib/shared/system/engine-binary.js';
import { withLauncherRequest } from '../lib/shared/system/launcher-request.js';

const startFailureCode = 2;
const signalExitBase = 128;
const forwardedSignals = ['SIGINT', 'SIGTERM', 'SIGHUP'] as const;
// The engine never sends SIGKILL to itself and the launcher does not forward it, so it is the system's: on Linux and
// macOS that is almost always the out-of-memory killer, which leaves no other trace in a CI log.
const killedMessage =
  "Loadwise's scan engine was killed (SIGKILL), usually because the machine or container ran out of memory: give it more memory or scan a smaller folder.";
// The checkers Node can watch, starting the engine for each scan. The others refuse the option.
const watchedCheckers = new Set(['perf', 'rel', 'a11y']);

// Commands other than check that the engine runs whole, help and errors included, by their first two arguments.
const standaloneCommands = new Map([
  ['rel contracts', 'contracts'],
  ['rel migrations', 'migrations'],
  ['sec dockerfile', 'dockerfile'],
]);

function engineStartFailure(error: Error): string {
  return `Loadwise could not start its scan engine: ${error.message}`;
}

interface GoCheck {
  binary: string;
  args: string[];
  env: NodeJS.ProcessEnv;
}

// packageRoot of lib/shared/package-root.ts: the nearest folder above the built bin/ that has a package.json.
function packageRootAbove(directory: string, exists: (file: string) => boolean): string {
  for (let folder = directory; ; folder = path.dirname(folder)) {
    if (exists(path.join(folder, 'package.json'))) return folder;
    if (folder === path.dirname(folder)) throw new Error('No package.json above ' + directory);
  }
}

// The Node command the engine starts under --online with the folder to look up (checkrun/online.go), with this
// process's own Node options, such as those for a proxy or certificates.
function dependencyHelper(binDirectory: string): string {
  const script = path.join(binDirectory, '..', 'lib', 'security', 'deps', 'report-helper.js');
  return JSON.stringify([process.execPath, ...process.execArgv, script]);
}

// An option that selected an engine Loadwise no longer has. The Go engine says that it was removed.
function namesRemovedEngine(options: readonly string[]): boolean {
  return options.some(
    (option, index) =>
      option === '--native' ||
      /^--engine=(?:js|native)$/.test(option) ||
      (option === '--engine' && ['js', 'native'].includes(options[index + 1] ?? '')),
  );
}

// `loadwise`, `loadwise <directory>` and `loadwise --report-crashes check` are checks that do not start with the word,
// which `loadwise-engine cli` reads itself. The concurrency option may come before the command word.
function isUnnamedCheck(argv: readonly string[]): boolean {
  if (argv[0] === 'check') return false;
  const words = argv.filter(
    (word, index) =>
      word !== '--concurrency' && argv[index - 1] !== '--concurrency' && !word.startsWith('--concurrency='),
  );
  const command = words[0] === '--report-crashes' ? words[1] : words[0];
  return command === undefined || command === 'check' || !recognizedCommands.has(command);
}

// Whether Node runs the command around the engine's scans: it watches for changes and applies fixes. A removed engine
// never starts either, because the engine answers that option whatever else the command line asks for.
function keptByNode(options: readonly string[], checker: string | undefined): boolean {
  if (namesRemovedEngine(options)) return false;
  if (checker === undefined) return options.includes('--watch');
  return options.includes('--fix') || (options.includes('--watch') && watchedCheckers.has(checker));
}

// The engine's own command line for `argv` (process.argv without node and the script), or undefined for a command of the
// Node CLI. `cli` and `checker` read the command line whole.
function engineArguments(argv: readonly string[]): string[] | undefined {
  const standalone = standaloneCommands.get(argv.slice(0, 2).join(' '));
  if (standalone) return [standalone, ...argv.slice(2)];
  const isChecker = checkerSubcommands.get(argv[0] ?? '')?.has(argv[1] ?? '') === false;
  const unnamedCheck = isUnnamedCheck(argv);
  if (argv[0] !== 'check' && !isChecker && !unnamedCheck) return undefined;
  if (keptByNode(optionsOf(argv), isChecker ? argv[0] : undefined)) return undefined;
  if (unnamedCheck) return ['cli', ...argv];
  return isChecker ? ['checker', ...argv] : [...argv];
}

function optionsOf(args: readonly string[]): readonly string[] {
  const endOfOptions = args.indexOf('--');
  return endOfOptions === -1 ? args : args.slice(0, endOfOptions);
}

/** Where an engine run starts from; the optional parts default to what this process runs on. */
interface EngineLocation {
  environment: NodeJS.ProcessEnv;
  binDirectory: string;
  cwd: string;
  platform?: NodeJS.Platform;
  exists?: (file: string) => boolean;
  plugAndPlay?: boolean;
}

/** How to start the engine with `args`. Throws EngineInstallError when there is no engine binary to start. */
function engineRun(args: readonly string[], location: EngineLocation): GoCheck {
  const {
    environment,
    binDirectory,
    cwd,
    platform = process.platform,
    exists = fs.existsSync,
    plugAndPlay = process.versions.pnp !== undefined,
  } = location;
  const packageRoot = packageRootAbove(binDirectory, exists);
  // Yarn Plug'n'Play has no node_modules folder for the engine to walk, so Node resolves ast-grep for it.
  const astGrep = plugAndPlay ? findAstGrepBinary(packageRoot) : undefined;
  return {
    binary: resolveEngineBinary({ packageRoot, environment, cwd, platform, exists }),
    args: [...args],
    env: {
      LOADWISE_PACKAGE_ROOT: packageRoot,
      ...(astGrep && { LOADWISE_AST_GREP_DIR: path.dirname(astGrep) }),
      ...(optionsOf(args).includes('--online') && { LOADWISE_DEPENDENCY_HELPER: dependencyHelper(binDirectory) }),
    },
  };
}

/** The engine command that runs the command line `argv` whole, or undefined when it is a command of the Node CLI. */
function goCheck(argv: readonly string[], location: EngineLocation): GoCheck | undefined {
  const args = engineArguments(argv);
  return args && engineRun(args, location);
}

/** Runs the Go check with the terminal's streams; resolves to its exit code. */
function spawnGoCheck({ binary, args, env }: GoCheck): Promise<number> {
  return new Promise((resolve) => {
    const child = spawn(binary, args, {
      stdio: 'inherit',
      windowsHide: true,
      env: childEnvironment(env),
    });
    const forward = (signal: NodeJS.Signals) => child.kill(signal);
    const settle = (code: number) => {
      for (const signal of forwardedSignals) process.off(signal, forward);
      resolve(code);
    };
    for (const signal of forwardedSignals) process.on(signal, forward);
    child.on('error', (error) => {
      process.stderr.write(engineStartFailure(error) + '\n');
      settle(startFailureCode);
    });
    child.on('exit', (code, signal) => {
      if (signal === 'SIGKILL') process.stderr.write(killedMessage + '\n');
      settle(code ?? (signal ? signalExitBase + os.constants.signals[signal] : 2));
    });
  });
}

// The command line as the user typed it from its command word on, which a crash report names.
function typedCommandLine([engineCommand, ...args]: readonly string[]): string[] {
  if (engineCommand === 'checker') return args;
  if (engineCommand === 'dockerfile') return ['sec', 'dockerfile', ...args];
  return ['check', ...args];
}

/** Runs the Go check, then what it leaves to Node; resolves to the check's exit code. */
async function runGoCheck(check: GoCheck): Promise<number> {
  // The contract and migration commands ask the launcher for nothing.
  if (check.args[0] === 'contracts' || check.args[0] === 'migrations') return spawnGoCheck(check);
  return withLauncherRequest(typedCommandLine(check.args), check.env, (env) => spawnGoCheck({ ...check, env }));
}

export { engineRun, engineStartFailure, goCheck, killedMessage, runGoCheck };
export type { GoCheck };
