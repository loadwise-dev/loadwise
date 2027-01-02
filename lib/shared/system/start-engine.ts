// Runs the engine for the GitHub Action and keeps what it prints.
import { spawn, type ChildProcessByStdio } from 'node:child_process';
import type { Readable } from 'node:stream';
import { checkerGroupVariable } from '../check-watch-process.js';
import { stopChildGracefully, trackCheckerChild } from '../reporting/spawn-checker.js';
import { engineStartFailure, killedMessage, type GoCheck } from '../../../bin/go-check.js';
import { engineEnvironment } from './child-environment.js';
import { engineCommand } from './go-binary.js';
import { withLauncherRequest } from './launcher-request.js';
import { CliUsageError } from './sentry.js';

type EngineOutput = { code: number; stdout: string; stderr: string };

/** Runs the engine with `args` and keeps what it prints. */
function startEngine(args: readonly string[], variables: NodeJS.ProcessEnv = {}): Promise<EngineOutput> {
  // `checker` is the engine's own word, not one of the command line a crash report names.
  const argv = args[0] === 'checker' ? args.slice(1) : args;
  const run = engineCommand(args);
  return withLauncherRequest(argv, { ...run.env, ...variables }, (env) => captureEngine({ ...run, env }));
}

const MAX_OUTPUT_BYTES = 64 * 1024 * 1024;

function captureEngine({ binary, args, env }: GoCheck): Promise<EngineOutput> {
  return new Promise((resolve, reject) => {
    const detached = process.platform !== 'win32' && process.env[checkerGroupVariable] !== '1';
    const failToStart = (error: NodeJS.ErrnoException) => reject(new CliUsageError(engineStartFailure(error)));
    let engine: ChildProcessByStdio<null, Readable, Readable>;
    try {
      engine = spawn(binary, args, {
        detached,
        stdio: ['ignore', 'pipe', 'pipe'],
        windowsHide: true,
        env: engineEnvironment(args, { ...env, [checkerGroupVariable]: '1' }),
      });
    } catch (error) {
      if (!(error instanceof Error)) throw error;
      failToStart(error);
      return;
    }
    trackCheckerChild(engine, detached);
    const stdout: string[] = [];
    const stderr: string[] = [];
    let stdoutBytes = 0;
    let stderrBytes = 0;
    let outputFailure: CliUsageError | undefined;
    const failOutput = (error: Error) => {
      if (outputFailure) return;
      outputFailure = new CliUsageError(`Could not read the scan engine output: ${error.message}`);
      stopChildGracefully(engine);
    };
    engine.stdout.on('error', failOutput);
    engine.stderr.on('error', failOutput);
    engine.stdout.setEncoding('utf8').on('data', (chunk: string) => {
      stdoutBytes += Buffer.byteLength(chunk, 'utf8');
      if (stdoutBytes > MAX_OUTPUT_BYTES) return failOutput(new Error('output exceeded 64 MiB'));
      stdout.push(chunk);
    });
    engine.stderr.setEncoding('utf8').on('data', (chunk: string) => {
      stderrBytes += Buffer.byteLength(chunk, 'utf8');
      if (stderrBytes > MAX_OUTPUT_BYTES) return failOutput(new Error('stderr exceeded 64 MiB'));
      stderr.push(chunk);
    });
    engine.on('error', failToStart);
    engine.on('close', (code, signal) => {
      if (outputFailure) return reject(outputFailure);
      if (code === null)
        reject(new CliUsageError(signal === 'SIGKILL' ? killedMessage : `The scan was stopped by ${signal}.`));
      else resolve({ code, stdout: stdout.join(''), stderr: stderr.join('') });
    });
  });
}

export { startEngine };
