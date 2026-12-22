// `loadwise check`, with or without the word, the standalone checkers, `rel contracts`, `rel migrations` and
// `sec dockerfile` run as one Go
// process, before the CLI loads any checker code. The engine exits with fallbackExitCode, having printed nothing, when
// the Node CLI must run the command instead. Only node: built-ins, the dependency-free environment filter and the
// engine lookup are imported here, so deciding loads no checker code.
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

const fallbackExitCode = 3;
const signalExitBase = 128;
const forwardedSignals = ['SIGINT', 'SIGTERM', 'SIGHUP'] as const;
// The engine never sends SIGKILL to itself and the launcher does not forward it, so it is the system's: on Linux and
// macOS that is almost always the out-of-memory killer, which leaves no other trace in a CI log.
const killedMessage =
  "Loadwise's scan engine was killed (SIGKILL), usually because the machine or container ran out of memory: give it more memory or scan a smaller folder.\n";
// The modes of a standalone checker that the engine does not have. A --fix starts in Node, which has the engine scan.
const checkerNodeOptions = new Set(['--watch', '--fix']);
// A request for help or the version scans nothing, so the Node CLI answers it.
const informationOptions = ['--help', '-h', '--version', '-v'];

// Commands other than check that the engine runs whole, help and errors included, by their first two arguments.
const standaloneCommands = new Map([
  ['rel contracts', 'contracts'],
  ['rel migrations', 'migrations'],
  ['sec dockerfile', 'dockerfile'],
]);

interface GoCheck {
  binary: string;
  args: string[];
  env: NodeJS.ProcessEnv;
}

// packageRoot of lib/shared/package-root.ts: the nearest folder above the built bin/ that has a package.json.
function packageRootAbove(directory: string, exists: (file: string) => boolean): string | undefined {
  for (let folder = directory; ; folder = path.dirname(folder)) {
    if (exists(path.join(folder, 'package.json'))) return folder;
    if (folder === path.dirname(folder)) return undefined;
  }
}

// The Node command the engine starts under --online with the folder to look up (checkrun/online.go), with this
// process's own Node options, such as those for a proxy or certificates.
function dependencyHelper(binDirectory: string): string {
  const script = path.join(binDirectory, '..', 'lib', 'security', 'deps', 'report-helper.js');
  return JSON.stringify([process.execPath, ...process.execArgv, script]);
}

// An option that selected the TypeScript engine, which the Go engine answers by saying that it was removed.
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

// Whether the options need the Node CLI. An option that selected the TypeScript engine never does: the Go engine says
// that it was removed, whatever else the command line asks for.
function keptByNode(
  options: readonly string[],
  command: { isCheck: boolean; isChecker: boolean; unnamedCheck: boolean },
): boolean {
  if (command.unnamedCheck && options.some((option) => informationOptions.includes(option))) return true;
  if (namesRemovedEngine(options)) return false;
  if (command.isCheck) return options.includes('--watch');
  return command.isChecker && options.some((option) => checkerNodeOptions.has(option));
}

/**
 * The Go command to start for the command line `argv` (process.argv without node and the script), or undefined when the
 * Node CLI runs it: another command, LOADWISE_ENGINE=js (or non-go value), LOADWISE_GO_CHECK=0, or no engine binary where resolveEngineBinary of lib/shared/system/engine-binary.ts looks for it. Throws
 * its EngineInstallError when the engine package npm installed is not the one this release pins.
 *
 * These commands default to Go whenever LOADWISE_ENGINE is unset and the engine binary exists. A checker `check`
 * started that reports its findings back over IPC stays in Node, because the Go process cannot.
 */
function goCheck(
  argv: readonly string[],
  env: NodeJS.ProcessEnv,
  binDirectory: string,
  cwd: string,
  platform: NodeJS.Platform = process.platform,
  exists: (file: string) => boolean = fs.existsSync,
  plugAndPlay: boolean = process.versions.pnp !== undefined,
): GoCheck | undefined {
  const unnamedCheck = isUnnamedCheck(argv);
  const isCheck = argv[0] === 'check' || unnamedCheck;
  const command = isCheck ? 'check' : standaloneCommands.get(argv.slice(0, 2).join(' '));
  const isChecker = !command && checkerSubcommands.get(argv[0] ?? '')?.has(argv[1] ?? '') === false;
  if (!command && !isChecker) return undefined;
  if (env.LOADWISE_GO_CHECK === '0' || env.LOADWISE_INTERNAL_COLLECT_FIX_SIGNALS === '1') return undefined;
  const selected = env.LOADWISE_ENGINE;
  if (selected !== undefined && selected !== '' && selected !== 'go') return undefined;
  // `cli` and `checker` read the command line whole.
  const args = argv.slice(unnamedCheck ? 0 : isCheck || isChecker ? 1 : 2);
  const endOfOptions = args.indexOf('--');
  const options = endOfOptions === -1 ? args : args.slice(0, endOfOptions);
  if (keptByNode(options, { isCheck, isChecker, unnamedCheck })) return undefined;
  const packageRoot = packageRootAbove(binDirectory, exists);
  if (!packageRoot) return undefined;
  const binary = resolveEngineBinary({ packageRoot, environment: env, cwd, platform, exists });
  if (!binary) return undefined;
  // Yarn Plug'n'Play has no node_modules folder for the engine to walk, so Node resolves ast-grep for it.
  const astGrep = plugAndPlay ? findAstGrepBinary(packageRoot) : undefined;
  return {
    binary,
    args: unnamedCheck ? ['cli', ...args] : command ? [command, ...args] : ['checker', ...argv],
    env: {
      LOADWISE_PACKAGE_ROOT: packageRoot,
      ...(astGrep && { LOADWISE_AST_GREP_DIR: path.dirname(astGrep) }),
      ...((isCheck || isChecker) &&
        options.includes('--online') && { LOADWISE_DEPENDENCY_HELPER: dependencyHelper(binDirectory) }),
    },
  };
}

/** Runs the Go check with the terminal's streams; resolves to its exit code, or fallbackExitCode when it cannot start. */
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
    child.on('error', () => settle(fallbackExitCode));
    child.on('exit', (code, signal) => {
      if (signal === 'SIGKILL') process.stderr.write(killedMessage);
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

export { fallbackExitCode, goCheck, runGoCheck };
export type { GoCheck };
