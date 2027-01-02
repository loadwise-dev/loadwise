import { constants } from 'node:buffer';
import { spawn } from 'node:child_process';

const RUN_TIMEOUT_MS = 20 * 60 * 1000;
// Captured output becomes one string, and V8 cannot build a longer one: a larger cap would hold the whole output and
// then fail with an uncaught exception instead of reporting it as too large. UTF-8 never decodes to more characters
// than bytes, so a byte count within this limit always fits.
const MAX_STRING_BYTES = constants.MAX_STRING_LENGTH;
export const MAX_OUTPUT_BYTES = Math.min(1024 * 1024 * 1024, MAX_STRING_BYTES);
const MAX_STDERR_BYTES = 4096;

interface BoundedCapture {
  push(chunk: Buffer | string): void;
  text(): string;
  readonly truncated: boolean;
  readonly bytes: number;
}

const UTF8_CONTINUATION_MASK = 0xc0;
const UTF8_CONTINUATION_BITS = 0x80;

// Length of the longest prefix that does not end in the middle of a multi-byte character.
function utf8SafeLength(buffer: Buffer): number {
  let end = buffer.length;
  while (end > 0 && (buffer[end - 1] & UTF8_CONTINUATION_MASK) === UTF8_CONTINUATION_BITS) end--;
  if (end === 0) return 0;
  const lead = buffer[end - 1];
  const expected = lead >= 0xf0 ? 4 : lead >= 0xe0 ? 3 : lead >= 0xc0 ? 2 : 1;
  return buffer.length - (end - 1) >= expected ? buffer.length : end - 1;
}

const capturableBytes = (maxBytes: number): number => Math.min(maxBytes, MAX_STRING_BYTES);

export function createBoundedCapture(requestedBytes: number): BoundedCapture {
  const maxBytes = capturableBytes(requestedBytes);
  const chunks: Buffer[] = [];
  let bytes = 0;
  let truncated = false;
  return {
    push(chunk: Buffer | string) {
      const buffer = typeof chunk === 'string' ? Buffer.from(chunk, 'utf8') : chunk;
      if (truncated) return;
      if (bytes + buffer.length > maxBytes) {
        truncated = true;
        // Keep the raw prefix: a character split across chunks is trimmed once in text().
        chunks.push(buffer.subarray(0, maxBytes - bytes));
        bytes = maxBytes;
        return;
      }
      chunks.push(buffer);
      bytes += buffer.length;
    },
    text() {
      const retained = Buffer.concat(chunks);
      return (truncated ? retained.subarray(0, utf8SafeLength(retained)) : retained).toString('utf8');
    },
    get truncated() {
      return truncated;
    },
    get bytes() {
      return bytes;
    },
  };
}

interface CapturedRun {
  stdout: string;
  stderrNotice: string | undefined;
  status: number;
}

export function spawnCaptured(
  command: string,
  args: readonly string[],
  cwd: string,
  label: string,
  {
    maxOutputBytes = MAX_OUTPUT_BYTES,
    timeoutMs = RUN_TIMEOUT_MS,
    detectNotice,
  }: { maxOutputBytes?: number; timeoutMs?: number; detectNotice?: (chunk: Buffer) => string | undefined } = {},
): Promise<CapturedRun> {
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, { cwd, windowsHide: true, stdio: ['ignore', 'pipe', 'pipe'] });
    const stdout = createBoundedCapture(maxOutputBytes);
    const stderr = createBoundedCapture(MAX_STDERR_BYTES);
    const timer = setTimeout(() => {
      child.kill('SIGKILL');
      reject(new Error(`${label}: timed out`));
    }, timeoutMs);
    child.stdout.on('data', (chunk: Buffer) => stdout.push(chunk));
    let stderrNotice: string | undefined;
    child.stderr.on('data', (chunk: Buffer) => {
      stderr.push(chunk);
      stderrNotice ??= detectNotice?.(chunk);
    });
    child.on('error', (error: Error) => {
      clearTimeout(timer);
      reject(new Error(`${label}: ${error.message}`));
    });
    child.on('close', (code, signal) => {
      clearTimeout(timer);
      const errText = stderrNotice ?? stderr.text().trim();
      const errSuffix = errText ? `: ${errText}${!stderrNotice && stderr.truncated ? ' (stderr truncated)' : ''}` : '';
      if (stdout.truncated) {
        reject(new Error(`${label}: stdout exceeded ${capturableBytes(maxOutputBytes)} bytes (truncated)${errSuffix}`));
        return;
      }
      if (signal !== null || code === null) {
        const reason = signal ? `terminated by ${signal}` : 'closed without an exit code';
        reject(new Error(`${label}: ${reason}${errSuffix}`));
        return;
      }
      if (code !== 0) {
        const outText = stdout.text();
        if (!outText.trim()) {
          reject(new Error(`${label}: exited with code ${code}${errSuffix}`));
          return;
        }
      }
      resolve({ stdout: stdout.text(), stderrNotice, status: code });
    });
  });
}

export async function spawnWithBoundedOutput(
  command: string,
  args: readonly string[],
  cwd: string,
  label: string,
  maxOutputBytes = MAX_OUTPUT_BYTES,
): Promise<string> {
  return (await spawnCaptured(command, args, cwd, label, { maxOutputBytes })).stdout;
}
