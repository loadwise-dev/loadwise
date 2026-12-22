// Receive strings from streams with setEncoding('utf8'), which joins partial code points
// across chunks. Keep a contiguous prefix even when another small chunk would fit later.
export const defaultMaxOutputBytes = 64 * 1024 * 1024;

export class ChildOutput {
  private used = 0;
  private text = '';
  private truncated = false;
  private readonly maxBytes: number;

  constructor(maxBytes = defaultMaxOutputBytes) {
    this.maxBytes = maxBytes;
  }

  /** Returns true exactly once, on the first overflow. */
  append(chunk: string): boolean {
    if (this.truncated) return false;
    const size = Buffer.byteLength(chunk);
    const remaining = this.maxBytes - this.used;
    if (size <= remaining) {
      this.text += chunk;
      this.used += size;
      return false;
    }
    // A streaming decode holds back a partial final character rather than emitting U+FFFD.
    const prefix = Buffer.from(chunk).subarray(0, remaining);
    this.text += new TextDecoder('utf-8', { ignoreBOM: true }).decode(prefix, { stream: true });
    this.truncated = true;
    return true;
  }

  get value(): string {
    return this.truncated ? this.text + '\nChecker diagnostics truncated at ' + this.maxBytes + ' bytes.\n' : this.text;
  }
}
