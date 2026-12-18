import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import type * as TypeScript from 'typescript';
import { normalizeSlashes } from './posix-path.js';

const requireModule = createRequire(import.meta.url);
// An unfinished string still consumes its contents so escaped quotes are never rescanned.
const stringToken = /"(?:\\[\s\S]|[^"\\])*(?:"|\\?$)/.source;
const commentsAndStrings = new RegExp(String.raw`${stringToken}|//[^\r\n]*|/\*[\s\S]*?(?:\*/|$)`, 'g');
const trailingCommasAndStrings = new RegExp(String.raw`${stringToken}|,\s*([}\]])`, 'g');

function jsoncError(
  format: string,
  filename: string,
  source: string,
  offset: number | undefined,
  detail = 'Invalid JSON syntax',
) {
  if (offset === undefined) return new Error('Invalid ' + format + ' in ' + filename);
  const lines = source.slice(0, offset).split(/\r\n|\r|\n/);
  const column = (lines.at(-1)?.length ?? 0) + 1;
  return new Error('Invalid ' + format + ' in ' + filename + ':' + lines.length + ':' + column + ': ' + detail);
}

function maskJsonComments(filename: string, source: string): string {
  // Spacing keeps V8 and duplicate-key offsets in the original text, including escaped quotes.
  return source.replaceAll(commentsAndStrings, (token, offset: number) => {
    if (token.startsWith('"')) return token;
    if (token.startsWith('/*') && (token.length < '/**/'.length || !token.endsWith('*/')))
      throw jsoncError('JSONC', filename, source, offset, 'Unterminated block comment');
    return token.replaceAll(/[^\r\n]/g, ' ');
  });
}

/** `format` names the file kind in the message; a plain JSON file reuses this helper for its line and column. */
function jsoncSyntaxError(filename: string, source: string, error: SyntaxError, format = 'JSONC'): Error {
  const position = / at position (\d+)(?: \(line \d+ column \d+\))?$/.exec(error.message);
  if (position) return jsoncError(format, filename, source, Number(position[1]));
  if (error.message === 'Unexpected end of JSON input') return jsoncError(format, filename, source, source.length);

  // Some V8 diagnostics include a snippet of policy data and no position. Use the already
  // installed compiler only for those failures, and never include the input text in the error.
  const compiler: Pick<typeof TypeScript, 'parseConfigFileTextToJson'> = requireModule('typescript');
  const offset = compiler.parseConfigFileTextToJson(normalizeSlashes(filename), source).error?.start;
  if (offset !== undefined) return jsoncError(format, filename, source, offset);

  // TypeScript accepts trailing commas in its configuration format. JSON.parse still rejects them.
  for (const match of source.matchAll(trailingCommasAndStrings)) {
    if (match[1]) return jsoncError(format, filename, source, match.index + match[0].length - 1, 'Trailing comma');
  }
  return jsoncError(format, filename, source, undefined);
}

/**
 * Reads a user-authored policy file. Like loadwise.config, a file named `*.jsonc` may hold comments and
 * its syntax errors carry a line and column; a strict JSON file's syntax error stays a `SyntaxError` so
 * each caller keeps its own message. `contents` is the comment-masked text, with the original offsets.
 */
function readPolicyJsonFile(filename: string): { value: unknown; contents: string } {
  const text = fs.readFileSync(filename, 'utf8').replace(/^\uFEFF/, '');
  const jsonc = path.extname(filename).toLowerCase() === '.jsonc';
  const contents = jsonc ? maskJsonComments(filename, text) : text;
  try {
    return { value: JSON.parse(contents), contents };
  } catch (error) {
    if (jsonc && error instanceof SyntaxError) throw jsoncSyntaxError(filename, contents, error);
    throw error;
  }
}

export { jsoncSyntaxError, maskJsonComments, readPolicyJsonFile };
