import fs from 'node:fs';
import path from 'node:path';

// An unfinished string still consumes its contents so escaped quotes are never rescanned.
const stringToken = /"(?:\\[\s\S]|[^"\\])*(?:"|\\?$)/.source;
const commentsAndStrings = new RegExp(String.raw`${stringToken}|//[^\r\n]*|/\*[\s\S]*?(?:\*/|$)`, 'g');
// Strings, comments, punctuation, numbers in any JavaScript spelling, and whatever else runs up to a delimiter.
const jsonTokens = new RegExp(
  String.raw`${stringToken}|//[^\r\n]*|/\*[\s\S]*?(?:\*/|$)|[{}[\]:,]|-?(?:0[xX][\da-fA-F]+|(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?)|'(?:\\[\s\S]|[^'\\])*'?|[^\s{}\[\]:,"'/]+|\S`,
  'g',
);
const jsonValue = /^(?:"|-?\.?\d|(?:true|false|null)$|[{}[\]:,]$)/;

// V8 names no position for an unexpected token, so find the first one that cannot stand where it does. A trailing
// comma comes last: every other fault is reported before it.
function firstFault(source: string): { offset: number; detail?: string } | undefined {
  let previous = '';
  let trailingComma: number | undefined;
  for (const match of source.matchAll(jsonTokens)) {
    const token = match[0];
    if (token.startsWith('//') || token.startsWith('/*')) continue;
    const closes = token === '}' || token === ']';
    const misplaced =
      (previous === ':' && (closes || token === ',' || token === ':')) ||
      (['', '{', '[', ','].includes(previous) && (token === ',' || token === ':'));
    if (misplaced || !jsonValue.test(token)) return { offset: match.index };
    if (closes && previous === ',') trailingComma ??= match.index;
    previous = token;
  }
  return trailingComma === undefined ? undefined : { offset: trailingComma, detail: 'Trailing comma' };
}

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

  // Some V8 diagnostics include a snippet of policy data and no position. Never include the input text in the error.
  const fault = firstFault(source);
  return jsoncError(format, filename, source, fault?.offset, fault?.detail);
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
