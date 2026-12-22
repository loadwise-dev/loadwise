// One Go engine process answers the engine requests of a CLI process (`loadwise-engine serve`), so each process starts
// the engine and loads its bundled libraries once, and Node can do other work while the engine scans. The engine
// process is asynchronous by nature and the scans that call it are synchronous: a worker thread owns the process and
// the main thread blocks on a shared signal until the worker has a request's answer, as the program worker pool does.
//
// The session changes only how a request reaches the engine. When the session fails (the engine cannot start, stops
// mid-request or the worker goes silent), the request runs again in a one-shot `scan` process, as do the process's
// later requests, and that process reports any failure as it always has.
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import { fileURLToPath } from 'node:url';
import { MessageChannel, Worker, receiveMessageOnPort, type MessagePort } from 'node:worker_threads';
import { childEnvironment } from '../../shared/system/child-environment.js';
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
const answeredSlot = 0;
const heartbeatSlot = 1;
const workerModule = new URL('./engine-session-worker.js', import.meta.url);

class EngineSession {
  readonly key: string;
  private readonly worker: Worker;
  private readonly port: MessagePort;
  private readonly signal = new Int32Array(new SharedArrayBuffer(Int32Array.BYTES_PER_ELEMENT * 2));
  private readonly answers = new Map<number, SessionAnswer>();
  private nextId = 0;
  private closed = false;

  constructor(key: string, command: string, args: readonly string[]) {
    this.key = key;
    const { port1, port2 } = new MessageChannel();
    const workerData: SessionWorkerData = { command, args: [...args], port: port2, signal: this.signal };
    this.port = port1;
    try {
      this.worker = new Worker(workerModule, { workerData, transferList: [port2], execArgv: [] });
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

  close(): void {
    this.closed = true;
    this.port.close();
    void this.worker.terminate();
  }
}

let session: EngineSession | undefined;
let sessionFailed = false;
let serveCommand: ((binary: string) => { command: string; args: string[] }) | undefined;

function sessionKey(binary: string): string {
  return JSON.stringify([binary, process.cwd(), childEnvironment()]);
}

function engineSession(binary: string): EngineSession | undefined {
  // A bundle that left the worker module out scans one request per process.
  if (sessionFailed || process.env[sessionVariable] === '0' || !fs.existsSync(fileURLToPath(workerModule))) return;
  const key = sessionKey(binary);
  if (session?.key === key) return session;
  // The engine reads its working directory and environment when it starts.
  session?.close();
  session = undefined;
  const { command, args } = serveCommand?.(binary) ?? { command: binary, args: ['serve'] };
  try {
    session = new EngineSession(key, command, args);
  } catch {
    sessionFailed = true;
  }
  return session;
}

function scanOnce(binary: string, input: string): EngineRun {
  const run = spawnSync(binary, ['scan'], { input, encoding: 'utf8', maxBuffer: maxReplyBytes, windowsHide: true });
  return { status: run.status, stdout: run.stdout, stderr: run.stderr, ...(run.error && { error: run.error }) };
}

/** Hands `input` to the engine at `binary`; the answer is collected with `wait`, so Node can work in between. */
function startEngineRun(binary: string, input: string): PendingEngineRun {
  const current = engineSession(binary);
  const id = current?.submit(input);
  return {
    wait() {
      const answer = current && id !== undefined ? current.wait(id) : undefined;
      if (answer) return { status: answer.status, stdout: answer.stdout, stderr: answer.stderr };
      if (current) {
        sessionFailed = true;
        closeEngineSession();
      }
      return scanOnce(binary, input);
    },
  };
}

/** Ends the session; the next request starts a new one. */
function closeEngineSession(): void {
  session?.close();
  session = undefined;
}

/** For tests: how the session starts its engine, and a fresh start after a failure. */
function resetEngineSession(command?: (binary: string) => { command: string; args: string[] }): void {
  closeEngineSession();
  sessionFailed = false;
  serveCommand = command;
}

export { closeEngineSession, resetEngineSession, scanOnce, startEngineRun };
export type { EngineRun, PendingEngineRun };
