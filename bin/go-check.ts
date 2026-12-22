// `loadwise check` on the Go engine runs as one Go process when the engine reproduces its output, before the CLI
// loads any checker code. The engine exits with fallbackExitCode, having printed nothing, when the Node CLI must run
// the check instead. Only node: built-ins, the dependency-free environment filter and the engine lookup are imported
// here, so deciding loads no checker code.
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { childEnvironment } from '../lib/shared/system/child-environment.js';
import { resolveEngineBinary } from '../lib/shared/system/engine-binary.js';

const fallbackExitCode = 3;
const signalExitBase = 128;
const forwardedSignals = ['SIGINT', 'SIGTERM', 'SIGHUP'] as const;
// Options that select an engine, or that the Node CLI answers without scanning.
const nodeOnlyOptions = new Set(['--native', '--help', '-h', '--watch']);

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
 * The Go check to start for the command line `argv` (process.argv without node and the script), or undefined when the
 * Node CLI runs it: another command, LOADWISE_ENGINE=js (or non-go value), LOADWISE_GO_CHECK=0, an explicit engine
 * option, or no engine binary where resolveEngineBinary of lib/shared/system/engine-binary.ts looks for it. Throws
 * its EngineInstallError when the engine package npm installed is not the one this release pins.
 *
 * `check` defaults to Go whenever LOADWISE_ENGINE is unset and the engine binary exists. `rel migrations` runs on Go
 * only when LOADWISE_ENGINE=go. Standalone per-checker commands stay in Node because their flags and output formats
 * differ from `check --only`.
 */
function goCheck(
  argv: readonly string[],
  env: NodeJS.ProcessEnv,
  binDirectory: string,
  cwd: string,
  platform: NodeJS.Platform = process.platform,
  exists: (file: string) => boolean = fs.existsSync,
): GoCheck | undefined {
  const isCheck = argv[0] === 'check';
  const isMigrations = argv[0] === 'rel' && argv[1] === 'migrations';
  if ((!isCheck && !isMigrations) || env.LOADWISE_GO_CHECK === '0') return undefined;
  const selected = env.LOADWISE_ENGINE;
  if (isMigrations ? selected !== 'go' : selected !== undefined && selected !== '' && selected !== 'go')
    return undefined;
  const args = isCheck ? argv.slice(1) : argv.slice(2);
  const endOfOptions = args.indexOf('--');
  const options = endOfOptions === -1 ? args : args.slice(0, endOfOptions);
  if (
    isCheck &&
    options.some((option) => nodeOnlyOptions.has(option) || option === '--engine' || option.startsWith('--engine='))
  )
    return undefined;
  const packageRoot = packageRootAbove(binDirectory, exists);
  if (!packageRoot) return undefined;
  const binary = resolveEngineBinary({ packageRoot, environment: env, cwd, platform, exists });
  if (!binary) return undefined;
  return {
    binary,
    args: [isCheck ? 'check' : 'migrations', ...args],
    env: {
      LOADWISE_PACKAGE_ROOT: packageRoot,
      ...(isCheck && options.includes('--online') && { LOADWISE_DEPENDENCY_HELPER: dependencyHelper(binDirectory) }),
    },
  };
}

/** Runs the Go check with the terminal's streams; resolves to its exit code, or fallbackExitCode when it cannot start. */
function runGoCheck({ binary, args, env }: GoCheck): Promise<number> {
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
    child.on('exit', (code, signal) => settle(code ?? (signal ? signalExitBase + os.constants.signals[signal] : 2)));
  });
}

export { fallbackExitCode, goCheck, runGoCheck };
export type { GoCheck };
