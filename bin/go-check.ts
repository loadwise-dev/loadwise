// `loadwise check`, standalone checkers and the specialist commands listed below
// run as one Go process, before the CLI loads any command. Only node: built-ins and small modules are
// imported here, so a scan starts without the rest of the CLI.
import { spawn, type ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { Readable } from 'node:stream';
import { recognizedCommands } from '../lib/shared/check-options.js';
import { findAstGrepBinary } from '../lib/shared/system/ast-grep-binary.js';
import { checkerSubcommands } from '../lib/shared/system/checker-subcommands.js';
import { cliEnvironment, engineEnvironment } from '../lib/shared/system/child-environment.js';
import { resolveEngineBinary } from '../lib/shared/system/engine-binary.js';
import { withLauncherRequest } from '../lib/shared/system/launcher-request.js';

const startFailureCode = 2;
const signalExitBase = 128;
// Where the engine writes its exit code, after stdin, stdout and stderr (engine/cmd/loadwise-engine/exit.go).
const exitNoticeStream = 3;
const forwardedSignals = ['SIGINT', 'SIGTERM', 'SIGHUP'] as const;
// The engine never sends SIGKILL to itself and the launcher does not forward it, so it is the system's: on Linux and
// macOS that is almost always the out-of-memory killer, which leaves no other trace in a CI log.
const killedMessage =
  "Loadwise's scan engine was killed (SIGKILL), usually because the machine or container ran out of memory: give it more memory or scan a smaller folder.";
// The checkers with a watch. The others refuse the option.
const watchedCheckers = new Set(['perf', 'rel', 'a11y']);

// Commands other than check that the engine runs whole, help and errors included, by their first two arguments.
const standaloneCommands = new Map([
  ['perf plan', 'evidence-plan'],
  ['perf traces', 'evidence-traces'],
  ['rel contracts', 'contracts'],
  ['rel migrations', 'migrations'],
  ['sec dockerfile', 'dockerfile'],
  ['perf polyglot', 'perf-polyglot'],
  ['rel polyglot', 'rel-polyglot'],
  ['sec polyglot', 'sec-polyglot'],
  ['sec deps', 'sec-deps'],
]);
// Commands and requests the engine answers from its own texts and rule data, by their first or first two arguments.
// `--version` is not one: Node knows the answer before it could start the engine.
const informationCommands = new Set([
  '--help',
  '-h',
  'explain',
  'completion',
  'report-fp',
  'perf editor',
  'perf migrations',
  'perf contracts',
]);
// `perf agent` and `maint agent` are old names of `agent`.
const agentAliases = new Set(['perf agent', 'maint agent']);
// These look for running editors and agents, which only their own variables name, and send their own crash reports. The
// engine filters what its children get.
const wholeEnvironmentCommands = new Set(['editor', 'agent']);
// The engine reads their arguments as typed and sends their crash reports itself.
const engineCommands = new Set(['lsp', ...wholeEnvironmentCommands]);
// They leave nothing to the launcher once they have printed.
const selfContainedCommands = new Set(['contracts', 'migrations', 'info', ...engineCommands]);
// Only a leading crash flag, the command and its subcommand need original positions.
const commandPrefixLength = 3;

// The system is short of something, or the command line is too long: the engine file itself is fine.
const limitErrors = new Set(['ENAMETOOLONG', 'E2BIG', 'EMFILE', 'EAGAIN']);

function engineStartFailure(error: NodeJS.ErrnoException): string {
  const message = `Loadwise could not start its scan engine: ${error.message}.`;
  if (limitErrors.has(error.code ?? '')) return message;
  if (error.code !== 'EACCES')
    return `${message} The file may be missing, damaged or blocked by security software: install loadwise again, or allow the file.`;
  return `${message} Check that the file is executable. If the filesystem is mounted with noexec, install Loadwise where programs can run.`;
}

interface GoCheck {
  binary: string;
  args: string[];
  env: NodeJS.ProcessEnv;
  launcherArgs?: readonly string[];
}

// packageRoot of lib/shared/package-root.ts: the nearest folder above the built bin/ that has a package.json.
function packageRootAbove(directory: string, exists: (file: string) => boolean): string {
  for (let folder = directory; ; folder = path.dirname(folder)) {
    if (exists(path.join(folder, 'package.json'))) return folder;
    if (folder === path.dirname(folder)) throw new Error('No package.json above ' + directory);
  }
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

// Match the Node launcher's argument normalization without changing the environment. Keep the original positions
// so the engine still receives every concurrency option, including invalid values it needs to diagnose.
function commandLine(argv: readonly string[]) {
  const positions: number[] = [];
  const words: string[] = [];
  let concurrency: string | undefined;
  const options = optionsOf(argv);
  const optionCount = options.length;
  for (let index = 0; index < argv.length; index++) {
    const word = argv[index];
    if (index < optionCount && word === '--concurrency') {
      concurrency = argv[++index] ?? 'missing';
      continue;
    }
    if (index < optionCount && word.startsWith('--concurrency=')) {
      concurrency = word.slice('--concurrency='.length);
      continue;
    }
    if (positions.length < commandPrefixLength) positions.push(index);
    words.push(index < optionCount && word === '--all-findings' ? '--include-contextual' : word);
  }
  return { words, positions, options, concurrency };
}

// The command line without its leading --report-crashes and the command's name.
function withoutPrefix(argv: readonly string[], positions: readonly number[], first: number): string[] {
  return argv.filter((_, index) => !positions.slice(0, first + 1).includes(index));
}

function watches(options: readonly string[], checker: string | undefined): boolean {
  if (namesRemovedEngine(options) || !options.includes('--watch')) return false;
  return checker === undefined || watchedCheckers.has(checker);
}

// The engine's own command line for `argv` (process.argv without node and the script), or undefined for a command of the
// Node CLI. `cli` and `checker` read the command line whole.
function engineArguments(
  argv: readonly string[],
  { words, positions, options }: ReturnType<typeof commandLine>,
): readonly string[] | undefined {
  const first = words[0] === '--report-crashes' ? 1 : 0;
  const command = words[first] ?? '';
  const subcommand = words[first + 1] ?? '';
  if (informationCommands.has(command) || informationCommands.has(`${command} ${subcommand}`)) return ['info', ...argv];
  if (engineCommands.has(command)) return words.slice(first);
  if (command === 'baseline') return ['baseline', ...argv.filter((_, index) => index !== positions[first])];
  if (command === 'fix') return ['fix', ...withoutPrefix(argv, positions, first)];
  const twoWords = `${command} ${subcommand}`;
  const standalone = agentAliases.has(twoWords) ? 'agent' : standaloneCommands.get(twoWords);
  if (standalone) {
    const rest = argv.filter((_, index) => index !== positions[first] && index !== positions[first + 1]);
    return [standalone, ...rest];
  }
  const isChecker = checkerSubcommands.get(command)?.has(subcommand) === false;
  if (!isChecker && command !== 'check' && recognizedCommands.has(command)) return undefined;
  const checker = isChecker ? command : undefined;
  if (checker && options.includes('--fix') && !namesRemovedEngine(options))
    return ['checker-fix', checker, ...withoutPrefix(argv, positions, first)];
  if (!checker && options.includes('--tui') && !namesRemovedEngine(options)) return ['tui', ...argv];
  if (watches(options, checker)) return ['watch', ...argv];
  if (isChecker) return ['checker', ...argv];
  return argv[0] === 'check' ? argv : ['cli', ...argv];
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
    exists,
    plugAndPlay = process.versions.pnp !== undefined,
  } = location;
  const packageRoot = packageRootAbove(binDirectory, exists ?? fs.existsSync);
  // Yarn Plug'n'Play has no node_modules folder for the engine to walk, so Node resolves ast-grep for it.
  const astGrep = plugAndPlay ? findAstGrepBinary(packageRoot) : undefined;
  return {
    binary: resolveEngineBinary({ packageRoot, environment, cwd, platform, exists }),
    args: [...args],
    env: {
      LOADWISE_PACKAGE_ROOT: packageRoot,
      LOADWISE_NODE_PATH: process.execPath,
      LOADWISE_NODE_VERSION: process.version,
      ...(astGrep && { LOADWISE_AST_GREP_DIR: path.dirname(astGrep) }),
    },
  };
}

/** The engine command that runs the command line `argv` whole, or undefined when it is a command of the Node CLI. */
function goCheck(argv: readonly string[], location: EngineLocation): GoCheck | undefined {
  const line = commandLine(argv);
  const args = engineArguments(argv, line);
  if (!args) return undefined;
  const run = { ...engineRun(args, location), launcherArgs: line.words };
  // These commands start at their own name, so the global options reach them as the variables they stand for.
  if (engineCommands.has(args[0])) {
    if (line.words[0] === '--report-crashes') run.env.LOADWISE_CRASH_REPORTS = '1';
    if (line.concurrency !== undefined) run.env.LOADWISE_CONCURRENCY = line.concurrency;
  }
  return run;
}

function environmentOf(args: readonly string[], overrides: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
  if (wholeEnvironmentCommands.has(args[0])) return { ...process.env, ...overrides };
  return engineCommands.has(args[0]) ? cliEnvironment(args, overrides) : engineEnvironment(args, overrides);
}

/**
 * Runs the Go check with the terminal's streams; resolves to its exit code. The engine writes that code to a fourth
 * stream once it has printed everything: the system then takes gigabytes of memory back from it before it is gone, and
 * nobody has to wait for that.
 */
function spawnGoCheck({ binary, args, env }: GoCheck): Promise<number> {
  return new Promise((resolve) => {
    const failToStart = (error: NodeJS.ErrnoException) => process.stderr.write(engineStartFailure(error) + '\n');
    let child: ChildProcess;
    // A watch stops when its parent closes the IPC channel. The engine cannot see that channel, so its input says so.
    const watchesParent = args[0] === 'watch' && process.connected;
    const childEnv = {
      ...env,
      LOADWISE_EXIT_NOTICE: '1',
      ...(watchesParent && { LOADWISE_WATCH_STOP: 'stdin' }),
    };
    // Some refusals, such as a blocked or damaged executable on Windows, are thrown instead of emitted.
    try {
      child = spawn(binary, args, {
        stdio: [watchesParent ? 'pipe' : 'inherit', 'inherit', 'inherit', 'pipe'],
        windowsHide: true,
        env: environmentOf(args, childEnv),
      });
    } catch (error) {
      if (!(error instanceof Error)) throw error;
      failToStart(error);
      resolve(startFailureCode);
      return;
    }
    // Windows has no signals to send: kill would end a watch, which Ctrl+C reaches by itself, before it stops its scan.
    const stopsItself = args[0] === 'watch' && process.platform === 'win32';
    const forward = (signal: NodeJS.Signals) => stopsItself || child.kill(signal);
    const stopWatch = () => child.stdin?.end();
    if (watchesParent) process.once('disconnect', stopWatch);
    let settled = false;
    const settle = (code: number) => {
      settled = true;
      for (const signal of forwardedSignals) process.off(signal, forward);
      process.off('disconnect', stopWatch);
      resolve(code);
    };
    for (const signal of forwardedSignals) process.on(signal, forward);
    child.on('error', (error) => {
      failToStart(error);
      settle(startFailureCode);
    });
    let notice = '';
    const noticeStream = child.stdio[exitNoticeStream];
    const notices = noticeStream instanceof Readable ? noticeStream : undefined;
    notices?.setEncoding('utf8').on('data', (text: string) => {
      notice += text;
      if (!notice.endsWith('\n')) return;
      notices.destroy();
      child.unref();
      settle(Number(notice));
    });
    // An engine that is killed resets the stream; its exit says how it ended.
    notices?.on('error', () => undefined);
    child.on('exit', (code, signal) => {
      if (settled) return;
      if (signal === 'SIGKILL') process.stderr.write(killedMessage + '\n');
      settle(code ?? (signal ? signalExitBase + os.constants.signals[signal] : 2));
    });
  });
}

/** Runs the Go check, then what it leaves to Node; resolves to the check's exit code. */
async function runGoCheck(check: GoCheck): Promise<number> {
  if (selfContainedCommands.has(check.args[0])) return spawnGoCheck(check);
  return withLauncherRequest(check.launcherArgs ?? check.args, check.env, (env) => spawnGoCheck({ ...check, env }));
}

export { commandLine, engineRun, engineStartFailure, goCheck, killedMessage, runGoCheck };
export type { GoCheck };
