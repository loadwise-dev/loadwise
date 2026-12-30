// One Go engine process answers the engine requests of a CLI process (`loadwise-engine serve`), so each process starts
// the engine and loads its bundled libraries once, and Node can do other work while the engine scans. The engine
// process is asynchronous by nature and the scans that call it are synchronous: a worker thread owns the process and
// the main thread blocks on a shared signal until the worker has a request's answer, as the program worker pool does.
//
// The session changes only how a request reaches the engine. When the session fails (the engine cannot start, stops
// mid-request or the worker goes silent), the request runs again in a one-shot `scan` process, as do the process's
// later requests, and that process reports any failure as it always has.
import { constants } from 'node:buffer';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import { MessageChannel, Worker, receiveMessageOnPort, type MessagePort } from 'node:worker_threads';
import { packagePath } from '../package-root.js';
import { childEnvironment } from './child-environment.js';
import { errorCode } from './error-code.js';
import type { SessionAnswer, SessionRequest, SessionWorkerData } from './engine-session-worker.js';

/** What an engine process left, as spawnSync reports it. */
interface EngineRun {
  status: number | null;
  stdout: string;
  stderr: string;
  error?: Error;
}

interface PendingEngineRun {
  /** Blocks until the engine has answered the request. */
  wait(): EngineRun;
}

/** Set to 0 to give every request its own `scan` process. */
const sessionVariable = 'LOADWISE_INTERNAL_ENGINE_SESSION';
// A report for a large monorepo holds every finding of every program.
const maxReplyBytes = 4 * 1024 * 1024 * 1024;
const pollMilliseconds = 1000;
// The worker beats every second from an otherwise idle event loop, so only a worker that never started or has died
// stays silent this long.
const silenceLimitMilliseconds = 30_000;
const shutdownGraceMilliseconds = 1_000;
const answeredSlot = 0;
const heartbeatSlot = 1;
const pidSlot = 2;
// Bundled editor entry points have different import.meta URLs but share one worker.
const workerModule = packagePath('dist/lib/shared/system/engine-session-worker.js');

type SessionKey = {
  binary: string;
  cwd: string;
  env: NodeJS.ProcessEnv;
};

function sameEnvironment(left: NodeJS.ProcessEnv, right: NodeJS.ProcessEnv): boolean {
  const leftKeys = Object.keys(left);
  const rightKeys = Object.keys(right);
  if (leftKeys.length !== rightKeys.length) return false;
  for (const name of leftKeys) {
    if (!Object.hasOwn(right, name) || left[name] !== right[name]) return false;
  }
  return true;
}

function sameSessionKey(left: SessionKey, right: SessionKey): boolean {
  return left.binary === right.binary && left.cwd === right.cwd && sameEnvironment(left.env, right.env);
}

class EngineSession {
  readonly key: SessionKey;
  private readonly worker: Worker;
  private readonly port: MessagePort;
  private readonly signal = new Int32Array(new SharedArrayBuffer(Int32Array.BYTES_PER_ELEMENT * 3));
  private readonly answers = new Map<number, SessionAnswer>();
  private nextId = 0;
  private closed = false;

  constructor(key: SessionKey, command: string, args: readonly string[], env: NodeJS.ProcessEnv) {
    this.key = key;
    const { port1, port2 } = new MessageChannel();
    const workerData: SessionWorkerData = {
      command,
      args: [...args],
      cwd: key.cwd,
      port: port2,
      signal: this.signal,
      // The worker joins the entire reply into one JS string before sending it to the caller.
      maxReplyLength: constants.MAX_STRING_LENGTH,
    };
    this.port = port1;
    try {
      this.worker = new Worker(workerModule, { workerData, transferList: [port2], execArgv: [], env });
    } catch (error) {
      port1.close();
      port2.close();
      throw error;
    }
    // The blocked main thread sees a failed worker as its silence; the error event would otherwise end the process.
    this.worker.on('error', () => {});
    this.worker.unref();
  }

  submit(input: string): number {
    const id = this.nextId++;
    const request: SessionRequest = { id, input };
    this.port.postMessage(request);
    return id;
  }

  /** The request's answer, or undefined when the session can no longer answer it. */
  wait(id: number): Extract<SessionAnswer, { status: number }> | undefined {
    let lastHeartbeat = Atomics.load(this.signal, heartbeatSlot);
    let lastSignOfLife = Date.now();
    while (!this.closed) {
      const seen = Atomics.load(this.signal, answeredSlot);
      for (let message = receiveMessageOnPort(this.port); message; message = receiveMessageOnPort(this.port)) {
        const answer: SessionAnswer = message.message;
        this.answers.set(answer.id, answer);
      }
      const answer = this.answers.get(id);
      if (answer) {
        this.answers.delete(id);
        return 'lost' in answer ? undefined : answer;
      }
      const heartbeat = Atomics.load(this.signal, heartbeatSlot);
      if (heartbeat !== lastHeartbeat) {
        lastHeartbeat = heartbeat;
        lastSignOfLife = Date.now();
      } else if (Date.now() - lastSignOfLife >= silenceLimitMilliseconds) {
        return undefined;
      }
      Atomics.wait(this.signal, answeredSlot, seen, pollMilliseconds);
    }
    return undefined;
  }

  private stopEngineChild(): void {
    // Claim the PID only if the worker has not already observed the child's exit.
    const pid = Atomics.exchange(this.signal, pidSlot, 0);
    if (pid <= 0) return;
    try {
      process.kill(pid, 'SIGKILL');
    } catch (error) {
      const code = errorCode(error);
      if (code !== 'ESRCH' && code !== 'EPERM') throw error;
    }
  }

  close(keepEventLoop = false, force = false): Promise<void> {
    this.closed = true;
    // Closing the channel lets the worker deliver EOF to the engine before it exits.
    this.port.close();
    if (this.worker.threadId === -1) {
      this.stopEngineChild();
      return Promise.resolve();
    }
    if (force) {
      this.stopEngineChild();
      return this.worker.terminate().then(() => undefined);
    }
    if (keepEventLoop) this.worker.ref();
    return new Promise((resolve) => {
      const timer = setTimeout(() => {
        this.stopEngineChild();
        void this.worker.terminate();
      }, shutdownGraceMilliseconds);
      timer.unref();
      this.worker.once('exit', () => {
        clearTimeout(timer);
        this.worker.unref();
        resolve();
      });
    });
  }
}

let session: EngineSession | undefined;
let sessionFailed = false;
let serveCommand: ((binary: string) => { command: string; args: string[] }) | undefined;

function executionContext() {
  return { cwd: process.cwd(), env: childEnvironment() };
}

function engineSession(key: SessionKey): EngineSession | undefined {
  // A bundle that left the worker module out scans one request per process.
  if (sessionFailed || process.env[sessionVariable] === '0' || !fs.existsSync(workerModule)) return;
  const { binary, env } = key;
  if (session && sameSessionKey(session.key, key)) return session;
  // The engine reads its working directory and environment when it starts.
  void session?.close();
  session = undefined;
  const { command, args } = serveCommand?.(binary) ?? { command: binary, args: ['serve'] };
  try {
    session = new EngineSession(key, command, args, env);
  } catch {
    sessionFailed = true;
  }
  return session;
}

function scanOnce(binary: string, input: string, { cwd, env } = executionContext()): EngineRun {
  const run = spawnSync(binary, ['scan'], {
    input,
    encoding: 'utf8',
    maxBuffer: maxReplyBytes,
    windowsHide: true,
    cwd,
    env,
  });
  return { status: run.status, stdout: run.stdout, stderr: run.stderr, ...(run.error && { error: run.error }) };
}

/** Hands `input` to the engine at `binary`; the answer is collected with `wait`, so Node can work in between. */
function startEngineRun(binary: string, input: string): PendingEngineRun {
  const context = executionContext();
  const current = engineSession({ binary, ...context });
  const id = current?.submit(input);
  let result: EngineRun | undefined;
  return {
    wait() {
      if (result) return result;
      const answer = current && id !== undefined ? current.wait(id) : undefined;
      // A change of directory or environment may have already replaced this session.
      if (!answer && current && current === session) {
        sessionFailed = true;
        void current.close(false, true);
        session = undefined;
      }
      result = answer
        ? { status: answer.status, stdout: answer.stdout, stderr: answer.stderr }
        : scanOnce(binary, input, context);
      return result;
    },
  };
}

/** Detach immediately. Await the worker exit before removing its working directory on Windows. */
function closeEngineSession(force = false): Promise<void> | undefined {
  const exited = session?.close(true, force);
  session = undefined;
  return exited;
}

/** For tests: how the session starts its engine, and a fresh start after a failure. */
function resetEngineSession(command?: (binary: string) => { command: string; args: string[] }): void {
  void session?.close();
  session = undefined;
  sessionFailed = false;
  serveCommand = command;
}

export { closeEngineSession, resetEngineSession, scanOnce, startEngineRun };
export type { EngineRun, PendingEngineRun };
