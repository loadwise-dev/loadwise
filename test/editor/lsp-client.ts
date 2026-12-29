// A minimal Language Server Protocol client for the tests: it starts `loadwise lsp --stdio`, frames
// JSON-RPC messages, answers the server's requests and records its notifications.
import { spawn } from 'node:child_process';
import path from 'node:path';
import type { ChildProcessWithoutNullStreams } from 'node:child_process';
import { isRecord } from '../../lib/shared/system/is-record.js';
import { eventDeadlineMilliseconds } from '../shared/event-deadline.js';

/** A request the server sends to the editor; the handler returns the result. */
type ServerRequestHandler = (params: unknown) => unknown;

export interface Notification {
  method: string;
  params: unknown;
  /** performance.now() when the client received it. */
  receivedAt: number;
}

export interface LspClient {
  child: ChildProcessWithoutNullStreams;
  notifications: Notification[];
  /** The latest diagnostics per URI. */
  diagnostics: Map<string, unknown[]>;
  /** The server's requests, in order, with their method and parameters. */
  serverRequests: Notification[];
  request(method: string, params?: unknown): Promise<unknown>;
  notify(method: string, params?: unknown): void;
  onRequest(method: string, handler: ServerRequestHandler): void;
  logs(): string[];
  stderr(): string;
  exited: Promise<number | null>;
}

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const headerEnd = '\r\n\r\n';

function frame(message: object): string {
  const body = JSON.stringify({ jsonrpc: '2.0', ...message });
  return 'Content-Length: ' + Buffer.byteLength(body) + headerEnd + body;
}

function startLspClient(cwd: string, executable = cli, nodeArgs: readonly string[] = []): LspClient {
  const child = spawn(process.execPath, [...nodeArgs, executable, 'lsp', '--stdio'], { cwd, windowsHide: true });
  const pending = new Map<number, { resolve(value: unknown): void; reject(error: Error): void }>();
  const handlers = new Map<string, ServerRequestHandler>();
  const notifications: Notification[] = [];
  const serverRequests: Notification[] = [];
  const diagnostics = new Map<string, unknown[]>();
  let buffer = Buffer.alloc(0);
  let errors = '';
  let nextId = 1;
  let closed: Error | undefined;
  const recordError = (error: Error) => {
    errors += error.message + '\n';
  };
  child.on('error', recordError);
  function rejectRequests(error: Error): void {
    closed = error;
    for (const request of pending.values()) request.reject(error);
    pending.clear();
  }
  child.stdin.on('error', (error) => {
    recordError(error);
    if (child.pid !== undefined && child.exitCode === null && child.signalCode === null) rejectRequests(error);
  });
  // Close follows the final stdout response and stderr, including when startup fails.
  const exited = new Promise<number | null>((resolve) => {
    child.once('close', (code, signal) => {
      rejectRequests(new Error(`Language server closed with ${signal ?? `code ${code}`}.\n${errors}`));
      resolve(code);
    });
  });

  function send(message: object): boolean {
    if (closed || !child.stdin.writable) return false;
    // A false write result signals backpressure. The frame is still queued.
    child.stdin.write(frame(message));
    return true;
  }
  function answer(id: unknown, method: string, params: unknown): void {
    serverRequests.push({ method, params, receivedAt: performance.now() });
    const handler = handlers.get(method);
    // A handler may answer later, as a slow editor would.
    void Promise.resolve(handler ? handler(params) : null).then((result) => send({ id, result }));
  }
  function receive(message: unknown): void {
    if (!isRecord(message)) return;
    const { id, method, params } = message;
    if (typeof method === 'string' && id !== undefined) return answer(id, method, params);
    if (typeof method === 'string') {
      notifications.push({ method, params, receivedAt: performance.now() });
      if (method === 'textDocument/publishDiagnostics' && isRecord(params) && typeof params.uri === 'string') {
        diagnostics.set(params.uri, Array.isArray(params.diagnostics) ? params.diagnostics : []);
      }
      return;
    }
    if (typeof id !== 'number') return;
    const waiting = pending.get(id);
    pending.delete(id);
    if (isRecord(message.error)) waiting?.reject(new Error(String(message.error.message)));
    else waiting?.resolve(message.result);
  }
  child.stdout.on('data', (chunk: Buffer) => {
    buffer = Buffer.concat([buffer, chunk]);
    for (;;) {
      const end = buffer.indexOf(headerEnd);
      if (end === -1) return;
      const length = Number(/Content-Length: (\d+)/i.exec(buffer.subarray(0, end).toString())?.[1]);
      const start = end + headerEnd.length;
      if (buffer.length < start + length) return;
      receive(JSON.parse(buffer.subarray(start, start + length).toString('utf8')));
      buffer = buffer.subarray(start + length);
    }
  });
  child.stderr.setEncoding('utf8').on('data', (text: string) => {
    errors += text;
  });
  return {
    child,
    notifications,
    diagnostics,
    serverRequests,
    exited,
    request(method, params) {
      if (closed) return Promise.reject(closed);
      const id = nextId++;
      if (!send({ id, method, params })) {
        // A failed spawn has no pid. Wait for close to include the spawn error.
        if (child.pid === undefined || child.exitCode !== null || child.signalCode !== null)
          return exited.then(() => {
            throw closed ?? new Error('Language server closed.');
          });
        return Promise.reject(new Error('Language server input is closed.'));
      }
      return new Promise((resolve, reject) => pending.set(id, { resolve, reject }));
    },
    notify(method, params) {
      send({ method, params });
    },
    onRequest(method, handler) {
      handlers.set(method, handler);
    },
    logs: () =>
      notifications.flatMap(({ method, params }) =>
        method === 'window/logMessage' && isRecord(params) && typeof params.message === 'string'
          ? [params.message]
          : [],
      ),
    stderr: () => errors,
  };
}

async function until<Value>(
  probe: () => Value | undefined | false,
  what: string,
  timeoutMs = eventDeadlineMilliseconds(),
): Promise<Value> {
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    const value = probe();
    if (value !== undefined && value !== false) return value;
    if (Date.now() > deadline) throw new Error('Timed out waiting for ' + what);
    await new Promise((resolve) => setTimeout(resolve, 25));
  }
}

export { startLspClient, until };
