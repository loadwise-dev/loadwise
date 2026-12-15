import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { constants, promises as fs } from 'node:fs';
import { pipeline } from 'node:stream/promises';
import type { Readable } from 'node:stream';
import { parseAstGrepMatch, syntaxError } from '../shared/analysis/polyglot-compatibility.js';
import type { AstGrepMatch } from '../performance/types/ast-grep-match.js';

// ast-grep's path scanner skips long files. Stdin parses the entire unit, but
// the JSON stream can be much larger than the source because it repeats context.
const mebibyte = 1024 * 1024;
const maxInputBytes = 24 * mebibyte;
const maxOutputBytes = 192 * mebibyte;
const maxMatchBytes = mebibyte;
const maxMatches = 65_536;
const timeoutMs = 45_000;
const packageRule = {
  id: 'go-package-clause',
  language: 'Go',
  severity: 'hint',
  rule: { kind: 'package_clause' },
  message: 'Go package declaration.',
};

async function* boundedLines(output: Readable): AsyncGenerator<string> {
  let bytes = 0;
  let pending = '';
  for await (const chunk of output.setEncoding('utf8')) {
    bytes += Buffer.byteLength(chunk);
    if (bytes > maxOutputBytes) throw new RangeError('Go parser output exceeds the retry limit');
    const lines = (pending + chunk).split('\n');
    pending = lines.pop() ?? '';
    if (Buffer.byteLength(pending) > maxMatchBytes) throw new RangeError('Go parser match exceeds the retry limit');
    for (const line of lines) {
      if (Buffer.byteLength(line) > maxMatchBytes) throw new RangeError('Go parser match exceeds the retry limit');
      yield line;
    }
  }
  if (pending) throw new Error('Incomplete Go parser output');
}

async function readGoMatches(output: Readable): Promise<AstGrepMatch[] | undefined> {
  const matches: AstGrepMatch[] = [];
  let packageSeen = false;
  let bodyBytes = 0;
  for await (const line of boundedLines(output)) {
    const match = parseAstGrepMatch(line);
    if (!match) continue;
    if (match.ruleId === packageRule.id) {
      packageSeen = true;
      continue;
    }
    if (matches.length >= maxMatches) throw new RangeError('Too many Go parser matches');
    // Discard repeated source lines and captures. Only body comparisons need the match text.
    const { file, ruleId, message, range } = match;
    const text = ruleId === 'duplicate-body-candidate' ? match.text : '';
    bodyBytes += Buffer.byteLength(text);
    if (bodyBytes > maxInputBytes) throw new RangeError('Go duplicate evidence exceeds the retry limit');
    matches.push({ file, ruleId, message, range, text });
  }
  // Unlike path scans, stdin emits no per-file status. Require positive
  // evidence of a Go parse, even for a clean file with no diagnostics.
  return packageSeen || matches.some(syntaxError) ? matches : undefined;
}

export async function retryLargeGo(
  binary: string,
  config: string,
  rules: string,
  filename: string,
): Promise<AstGrepMatch[] | undefined> {
  if (!(await fs.stat(filename)).isFile()) return;
  const source = await fs.open(filename, constants.O_RDONLY | (constants.O_NONBLOCK ?? 0));
  try {
    const stat = await source.stat();
    const { size } = stat;
    if (!stat.isFile() || size > maxInputBytes || !size) return;
    const input = source.createReadStream({ autoClose: false, end: size });
    const child = spawn(
      binary,
      [
        'scan',
        '--config',
        config,
        '--inline-rules',
        rules + '\n---\n' + JSON.stringify(packageRule),
        '--custom-languages',
        'ignore',
        '--json=stream',
        '--stdin',
      ],
      { windowsHide: true, timeout: timeoutMs },
    );
    let failed = false;
    child.stderr.on('data', () => {
      failed = true;
    });
    try {
      const [[code], matches] = await Promise.all([
        once(child, 'close'),
        readGoMatches(child.stdout),
        pipeline(input, child.stdin),
      ]);
      if (!failed && code === 0 && input.bytesRead === size) return matches;
    } catch {
      if (child.exitCode === null && child.signalCode === null) child.kill();
      // Keep the size-limit warning; partial output cannot establish coverage.
    }
  } finally {
    await source.close();
  }
}
