// `loadwise check`, the standalone checkers, `rel contracts`, `rel migrations` and `sec dockerfile` run as one Go
// process, before the CLI loads any checker code. The engine exits with fallbackExitCode, having printed nothing, when
// the Node CLI must run the command instead. Only node: built-ins, the dependency-free environment filter and the
// engine lookup are imported here, so deciding loads no checker code.
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { findAstGrepBinary } from '../lib/shared/system/ast-grep-binary.js';
import { checkerSubcommands } from '../lib/shared/system/checker-subcommands.js';
import { childEnvironment } from '../lib/shared/system/child-environment.js';
import { resolveEngineBinary } from '../lib/shared/system/engine-binary.js';

const fallbackExitCode = 3;
const signalExitBase = 128;
const forwardedSignals = ['SIGINT', 'SIGTERM', 'SIGHUP'] as const;
// The engine never sends SIGKILL to itself and the launcher does not forward it, so it is the system's: on Linux and
// macOS that is almost always the out-of-memory killer, which leaves no other trace in a CI log.
const killedMessage =
  "Loadwise's scan engine was killed (SIGKILL), usually because the machine or container ran out of memory: give it more memory or scan a smaller folder.\n";
// Options that select another engine, or that only the Node CLI runs.
const nodeOnlyOptions = new Set(['--native', '--watch']);
// The modes of a standalone checker that the engine does not have. A --fix starts in Node, which has the engine scan.
const checkerNodeOptions = new Set(['--native', '--watch', '--fix']);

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

/**
 * The Go command to start for the command line `argv` (process.argv without node and the script), or undefined when the
 * Node CLI runs it: another command, LOADWISE_ENGINE=js (or non-go value), LOADWISE_GO_CHECK=0, an explicit engine
 * option, or no engine binary where resolveEngineBinary of lib/shared/system/engine-binary.ts looks for it. Throws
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
  const isCheck = argv[0] === 'check';
  const command = isCheck ? 'check' : standaloneCommands.get(argv.slice(0, 2).join(' '));
  const isChecker = !command && checkerSubcommands.get(argv[0] ?? '')?.has(argv[1] ?? '') === false;
  if (!command && !isChecker) return undefined;
  if (env.LOADWISE_GO_CHECK === '0' || env.LOADWISE_INTERNAL_COLLECT_FIX_SIGNALS === '1') return undefined;
  const selected = env.LOADWISE_ENGINE;
  if (selected !== undefined && selected !== '' && selected !== 'go') return undefined;
  const args = argv.slice(isCheck || isChecker ? 1 : 2);
  const endOfOptions = args.indexOf('--');
  const options = endOfOptions === -1 ? args : args.slice(0, endOfOptions);
  if (
    isCheck &&
    options.some((option) => nodeOnlyOptions.has(option) || option === '--engine' || option.startsWith('--engine='))
  )
    return undefined;
  if (isChecker && options.some((option) => checkerNodeOptions.has(option))) return undefined;
  const packageRoot = packageRootAbove(binDirectory, exists);
  if (!packageRoot) return undefined;
  const binary = resolveEngineBinary({ packageRoot, environment: env, cwd, platform, exists });
  if (!binary) return undefined;
  // Yarn Plug'n'Play has no node_modules folder for the engine to walk, so Node resolves ast-grep for it.
  const astGrep = plugAndPlay ? findAstGrepBinary(packageRoot) : undefined;
  return {
    binary,
    args: command ? [command, ...args] : ['checker', ...argv],
    env: {
      LOADWISE_PACKAGE_ROOT: packageRoot,
      ...(astGrep && { LOADWISE_AST_GREP_DIR: path.dirname(astGrep) }),
      ...((isCheck || isChecker) &&
        options.includes('--online') && { LOADWISE_DEPENDENCY_HELPER: dependencyHelper(binDirectory) }),
    },
  };
}

// Whether the check could leave the launcher something to do (lib/shared/system/launcher-request.ts): the editor
// setup hint needs a terminal, a crash report the user's opt-in.
function mayAskTheLauncher(args: readonly string[]): boolean {
  const interactive = Boolean(process.stdout.isTTY && process.stderr.isTTY) && !process.env.CI;
  const reports = process.env.LOADWISE_CRASH_REPORTS;
  return (
    interactive ||
    reports === '1' ||
    reports === 'true' ||
    Boolean(process.env.LOADWISE_SENTRY_DSN) ||
    args.includes('--report-crashes')
  );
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

/** Runs the Go check, then what it leaves to Node; resolves to the check's exit code. */
async function runGoCheck(check: GoCheck): Promise<number> {
  const argv = check.args[0] === 'checker' ? check.args.slice(1) : check.args;
  const asksTheLauncher = check.args[0] === 'check' || check.args[0] === 'checker';
  if (!asksTheLauncher || !mayAskTheLauncher(argv)) return spawnGoCheck(check);
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-launcher-'));
  const file = path.join(directory, 'request.json');
  try {
    const startedAt = Date.now();
    const code = await spawnGoCheck({ ...check, env: { ...check.env, LOADWISE_LAUNCHER_REQUEST: file } });
    if (fs.existsSync(file)) {
      const { handleLauncherRequest } = await import('../lib/shared/system/launcher-request.js');
      await handleLauncherRequest(file, argv, startedAt);
    }
    return code;
  } finally {
    fs.rmSync(directory, { recursive: true, force: true });
  }
}

export { fallbackExitCode, goCheck, runGoCheck };
export type { GoCheck };
