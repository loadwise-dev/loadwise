// The worker thread of an engine session (engine-session.ts): it starts `loadwise-engine serve`, writes each request
// as a frame, splits the engine's output at the "end" line that closes each request and hands every answer to the
// main thread, which may be blocked waiting for it.
import { spawn, type ChildProcessWithoutNullStreams } from 'node:child_process';
import { workerData, type MessagePort } from 'node:worker_threads';

interface SessionWorkerData {
  command: string;
  args: string[];
  cwd: string;
  maxReplyLength: number;
  port: MessagePort;
  /** Slot 0 counts answers, slot 1 counts heartbeats, slot 2 holds the engine PID when present. */
  signal: Int32Array;
}

interface SessionRequest {
  id: number;
  input: string;
}

/** A request's replies and the exit a one-shot scan would have ended with, or why the session cannot answer it. */
type SessionAnswer = { id: number; status: number; stdout: string; stderr: string } | { id: number; lost: string };

/** The line engine.Serve ends each request with (engine/internal/engine/serve.go). */
interface SessionEnd {
  kind: 'end';
  status: number;
  message?: string;
}

const endLine = '{"kind":"end"';
const heartbeatMilliseconds = 1000;
const shutdownKillMilliseconds = 500;
const pidSlot = 2;

function startSession({ command, args, cwd, port, signal, maxReplyLength }: SessionWorkerData): void {
  const waiting: number[] = [];
  let lostReason: string | undefined;

  const answer = (reply: SessionAnswer) => {
    port.postMessage(reply);
    Atomics.add(signal, 0, 1);
    Atomics.notify(signal, 0);
  };
  const lose = (reason: string) => {
    lostReason ??= reason;
    for (const id of waiting.splice(0)) answer({ id, lost: lostReason });
  };

  let shutdownTimer: NodeJS.Timeout | undefined;
  const notStarted = (error: Error) => `the engine session did not start (${error.message})`;
  let engine: ChildProcessWithoutNullStreams;
  try {
    engine = spawn(command, args, { cwd, stdio: ['pipe', 'pipe', 'pipe'], windowsHide: true });
  } catch (error) {
    // Thrown rather than emitted: answer every request, so the caller does not wait for a dead worker.
    if (!(error instanceof Error)) throw error;
    const reason = notStarted(error);
    port.on('message', ({ id }: SessionRequest) => answer({ id, lost: reason }));
    return;
  }
  if (signal.length > pidSlot) Atomics.store(signal, pidSlot, engine.pid ?? 0);
  engine.on('error', (error) => lose(notStarted(error)));
  // An inherited pipe can delay close after the PID is free to be reused.
  engine.once('exit', () => {
    if (shutdownTimer) clearTimeout(shutdownTimer);
    if (signal.length > pidSlot) Atomics.store(signal, pidSlot, 0);
  });
  engine.on('close', (code, signalName) => lose(`the engine session ended (${signalName ?? `exit ${code}`})`));
  // A broken pipe can leave the child running and the heartbeat alive with no way to receive an answer.
  const pipeError = (error: Error) => lose(`the engine session pipe failed (${error.message})`);
  engine.stdin.on('error', pipeError);
  engine.stdout.on('error', pipeError);
  engine.stderr.on('error', pipeError);
  const outputEnded = () => lose('the engine session output ended');
  engine.stdout.once('end', outputEnded);
  engine.stdout.once('close', outputEnded);
  // A request that fails reports its own message; anything else the engine prints is not part of an answer.
  engine.stderr.resume();
  engine.stdout.setEncoding('utf8');
  // A reply line is JSON, which holds no raw line break, so the end line is the only line that starts like it. Only the
  // start of each line is examined; the rest is kept as received.
  let replies: string[] = [];
  let replyLength = 0;
  let head = '';
  let lineKind: 'unknown' | 'reply' | 'end' = 'unknown';
  let endPieces: string[] = [];
  const finish = (line: string) => {
    const id = waiting.shift();
    let end: SessionEnd | undefined;
    try {
      end = JSON.parse(line);
    } catch {
      end = undefined;
    }
    if (id === undefined || typeof end?.status !== 'number') {
      if (id !== undefined) waiting.unshift(id);
      lose(id === undefined ? 'the engine answered a request it was not sent' : 'the engine sent an invalid end line');
      engine.kill();
      return;
    }
    answer({
      id,
      status: end.status,
      stdout: replies.join(''),
      stderr: end.message === undefined ? '' : `loadwise-engine: ${end.message}\n`,
    });
    replies = [];
    replyLength = 0;
  };
  engine.stdout.on('data', (chunk: string) => {
    for (let position = 0; position < chunk.length && lostReason === undefined;) {
      const newline = chunk.indexOf('\n', position);
      const piece = chunk.slice(position, newline === -1 ? chunk.length : newline + 1);
      position += piece.length;
      if (lineKind === 'unknown') {
        head += piece;
        if (head.length < endLine.length && !head.endsWith('\n')) continue;
        lineKind = head.startsWith(endLine) ? 'end' : 'reply';
        replyLength = lineKind === 'end' ? head.length : replyLength + head.length;
        (lineKind === 'end' ? endPieces : replies).push(head);
        head = '';
      } else {
        replyLength += piece.length;
        (lineKind === 'end' ? endPieces : replies).push(piece);
      }
      if (replyLength > maxReplyLength) {
        lose('the engine session reply exceeded the string length limit');
        engine.stdin.end();
        engine.kill();
        return;
      }
      if (!piece.endsWith('\n')) continue;
      if (lineKind === 'end') finish(endPieces.join(''));
      endPieces = [];
      lineKind = 'unknown';
    }
  });
  port.on('message', ({ id, input }: SessionRequest) => {
    if (lostReason !== undefined) {
      answer({ id, lost: lostReason });
      return;
    }
    waiting.push(id);
    try {
      engine.stdin.write(`${Buffer.byteLength(input)}\n`);
      engine.stdin.write(input);
    } catch {
      lose('the engine session pipe failed while writing a request');
    }
  });
  const heartbeat = setInterval(() => Atomics.add(signal, 1, 1), heartbeatMilliseconds);
  port.once('close', () => {
    clearInterval(heartbeat);
    engine.stdin.end();
    if (engine.exitCode === null && engine.signalCode === null) {
      shutdownTimer = setTimeout(() => {
        if (engine.exitCode === null && engine.signalCode === null) engine.kill();
      }, shutdownKillMilliseconds);
      shutdownTimer.unref();
    }
  });
}

startSession(workerData);

export type { SessionAnswer, SessionRequest, SessionWorkerData };
