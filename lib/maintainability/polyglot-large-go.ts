import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { constants, promises as fs } from 'node:fs';
import { pipeline } from 'node:stream/promises';
import type { Readable } from 'node:stream';
import { syntaxError } from '../shared/analysis/polyglot-compatibility.js';
import type { SpannedMatch } from './types/polyglot-scan.js';

// ast-grep buffers stdin results before writing. SARIF emits only the matched
// region, unlike JSON which repeats entire lines and ancestor captures per
// parameter. Limit the number of records in the parser itself as well.
const mebibyte = 1024 * 1024;
const maxInputBytes = 24 * mebibyte;
const maxLineBytes = 16 * 1024;
const maxOutputBytes = 64 * mebibyte;
const maxMatchBytes = mebibyte;
const parserResultLimit = 65_535;
const retryBudgetMs = 45_000;
const packageRule = {
  id: 'go-package-clause',
  language: 'Go',
  severity: 'hint',
  rule: { kind: 'package_clause' },
  message: 'Go package declaration.',
};

interface GoRegion {
  byteOffset: number;
  byteLength: number;
  startLine: number;
  startColumn: number;
  endLine: number;
  endColumn: number;
  snippet: { text: string };
}

interface GoResult {
  ruleId: string;
  message: { text: string };
  locations: { physicalLocation: { region: GoRegion } }[];
}

// A signature with thousands of names on one line can spend the whole
// timeout resolving positions. Stop feeding stdin before the parser starts.
async function* boundedSource(input: AsyncIterable<Buffer>) {
  let length = 0;
  for await (const chunk of input) {
    let offset = 0;
    while (offset < chunk.length) {
      const newline = chunk.indexOf('\n', offset);
      length += (newline < 0 ? chunk.length : newline) - offset;
      if (length > maxLineBytes) throw new RangeError('Go source line exceeds the retry limit');
      if (newline < 0) break;
      length = 0;
      offset = newline + 1;
    }
    yield chunk;
  }
}

function goMatch({ ruleId, message, locations }: GoResult, sourceBytes: number): SpannedMatch {
  const region = locations[0].physicalLocation.region;
  const { byteOffset, byteLength, startLine, startColumn, endLine, endColumn, snippet } = region;
  const positions = [startLine, startColumn, endLine, endColumn];
  if (
    typeof ruleId !== 'string' ||
    typeof message.text !== 'string' ||
    typeof snippet.text !== 'string' ||
    !positions.every((position) => Number.isSafeInteger(position) && position > 0) ||
    !Number.isSafeInteger(byteOffset) ||
    byteOffset < 0 ||
    byteLength !== Buffer.byteLength(snippet.text) ||
    byteLength > maxMatchBytes ||
    byteOffset + byteLength > sourceBytes
  )
    throw new Error('Invalid Go parser result');
  return {
    ruleId,
    file: 'STDIN',
    message: message.text,
    text: ruleId === 'duplicate-body-candidate' ? snippet.text : '',
    range: {
      start: { line: startLine - 1, column: startColumn - 1 },
      end: { line: endLine - 1, column: endColumn - 1 },
      byteOffset: { start: byteOffset, end: byteOffset + byteLength },
    },
  };
}

async function readGoMatches(output: Readable, sourceBytes: number): Promise<SpannedMatch[] | undefined> {
  let bytes = 0;
  const chunks: Buffer[] = [];
  for await (const chunk of output) {
    bytes += chunk.length;
    if (bytes > maxOutputBytes) throw new RangeError('Go parser output exceeds the retry limit');
    chunks.push(chunk);
  }
  const { runs } = JSON.parse(Buffer.concat(chunks).toString('utf8'));
  if (!Array.isArray(runs) || runs.length !== 1) return;
  const results: GoResult[] = runs[0].results;
  // At the limit we cannot distinguish a complete run from truncated output.
  if (!Array.isArray(results) || results.length >= parserResultLimit) return;
  const matches = results.map((result) => goMatch(result, sourceBytes));
  if (matches.reduce((total, match) => total + Buffer.byteLength(match.text), 0) > maxInputBytes) return;
  // Stdin emits no per-file status. Require evidence even for a clean file.
  if (!matches.some((match) => match.ruleId === packageRule.id || syntaxError(match))) return;
  return matches.filter((match) => match.ruleId !== packageRule.id);
}

// Share the deadline across batches, without charging ordinary scans before
// the first oversized Go file needs a retry.
export function createLargeGoRetry(binary: string, config: string) {
  let deadline: number | undefined;
  return async (rules: string, filename: string) => {
    const now = performance.now();
    deadline ??= now + retryBudgetMs;
    if (now >= deadline) return;
    return retryLargeGo(binary, config, rules, filename, deadline);
  };
}

async function retryLargeGo(
  binary: string,
  config: string,
  rules: string,
  filename: string,
  deadline: number,
): Promise<SpannedMatch[] | undefined> {
  if (!(await fs.stat(filename)).isFile()) return;
  const source = await fs.open(filename, constants.O_RDONLY | (constants.O_NONBLOCK ?? 0));
  try {
    const stat = await source.stat();
    const { size } = stat;
    if (!stat.isFile() || size > maxInputBytes || !size) return;
    const timeout = Math.floor(deadline - performance.now());
    if (timeout <= 0) return;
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
        '--format=sarif',
        '--max-results=' + parserResultLimit,
        '--inspect=summary',
        '--stdin',
      ],
      { windowsHide: true, timeout },
    );
    // Inspection and other non-fatal diagnostics go to stderr even on success.
    child.stderr.resume();
    try {
      const [[code], matches] = await Promise.all([
        once(child, 'close'),
        readGoMatches(child.stdout, size),
        pipeline(input, boundedSource, child.stdin),
      ]);
      if (code === 0 && input.bytesRead === size) return matches;
    } catch {
      if (child.exitCode === null && child.signalCode === null) child.kill();
      // Keep the size-limit warning; partial output cannot establish coverage.
    }
  } finally {
    await source.close();
  }
}
