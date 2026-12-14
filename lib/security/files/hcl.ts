// A minimal HCL reader for the Terraform checks: blocks with labels, attributes, quoted strings,
// heredocs and comments. Every character is read once. Expressions it does not model, such as
// references, function calls and interpolated strings, become an opaque value the checks skip.

type HclValue =
  | { kind: 'string'; value: string; literal: boolean }
  | { kind: 'bool'; value: boolean }
  | { kind: 'number'; value: number }
  | { kind: 'list'; items: HclValue[] }
  | { kind: 'other' };

interface HclAttribute {
  name: string;
  line: number;
  column: number;
  value: HclValue;
}

interface HclBlock {
  type: string;
  labels: string[];
  line: number;
  column: number;
  attributes: Map<string, HclAttribute>;
  blocks: HclBlock[];
}

interface Token {
  kind: 'ident' | 'string' | 'number' | 'punct' | 'newline';
  text: string;
  literal: boolean;
  line: number;
  column: number;
}

// Deeper nesting is valid HCL but never needed by the checks; it is skipped instead of recursed into.
const maxNesting = 32;
const identifierStart = /[A-Za-z_]/;
const identifierPart = /[\w-]/;
const heredocStart = /<<-?([A-Za-z_][\w-]*)[ \t]*\r?$/my;
const simpleEscapes: Record<string, string> = { n: '\n', r: '\r', t: '\t', '"': '"', '\\': '\\' };
const templateMarker = /(?:^|[^$%])[$%]\{/;
const opaque: HclValue = { kind: 'other' };

interface QuotedString {
  end: number;
  value: string;
  literal: boolean;
}

// Reads a quoted template from its opening quote. A quoted string cannot span lines, so an
// unterminated one ends at the line break.
function readQuoted(text: string, start: number, nesting: number): QuotedString {
  let value = '';
  let literal = true;
  let index = start + 1;
  while (index < text.length) {
    const char = text[index];
    if (char === '"') return { end: index + 1, value, literal };
    if (char === '\n') break;
    if (char === '\\') {
      value += simpleEscapes[text[index + 1]] ?? text[index + 1] ?? '';
      index += 2;
      continue;
    }
    if ((char === '$' || char === '%') && text[index + 1] === char && text[index + 2] === '{') {
      value += char + '{';
      index += 3;
      continue;
    }
    if ((char === '$' || char === '%') && text[index + 1] === '{') {
      literal = false;
      index = skipTemplateExpression(text, index + 2, nesting);
      continue;
    }
    value += char;
    index++;
  }
  return { end: index, value, literal: false };
}

// Skips a `${ ... }` sequence, including nested quoted strings, and returns the index after its brace.
function skipTemplateExpression(text: string, start: number, nesting: number): number {
  let braces = 1;
  let index = start;
  while (index < text.length) {
    const char = text[index];
    if (char === '\n') return index;
    if (char === '"' && nesting < maxNesting) {
      index = readQuoted(text, index, nesting + 1).end;
      continue;
    }
    if (char === '{') braces++;
    else if (char === '}' && --braces === 0) return index + 1;
    index++;
  }
  return index;
}

function tokenize(text: string): Token[] {
  const tokens: Token[] = [];
  let index = 0;
  let line = 1;
  let lineStart = 0;
  const push = (kind: Token['kind'], start: number, tokenText: string, literal = true) =>
    tokens.push({ kind, text: tokenText, literal, line, column: start - lineStart + 1 });
  // Reads only up to `to`: searching for the next line break would read past a comment on a long
  // line, and a line of many comments would be read once per comment.
  const skipLines = (from: number, to: number) => {
    for (let position = from; position < to; position++) {
      if (text[position] !== '\n') continue;
      line++;
      lineStart = position + 1;
    }
  };
  while (index < text.length) {
    const char = text[index];
    const next = text[index + 1];
    if (char === '\n') {
      push('newline', index, '\n');
      index++;
      line++;
      lineStart = index;
    } else if (char === ' ' || char === '\t' || char === '\r') {
      index++;
    } else if (char === '#' || (char === '/' && next === '/')) {
      const end = text.indexOf('\n', index);
      index = end === -1 ? text.length : end;
    } else if (char === '/' && next === '*') {
      const close = text.indexOf('*/', index + 2);
      const end = close === -1 ? text.length : close + 2;
      skipLines(index, end);
      index = end;
    } else if (char === '"') {
      const quoted = readQuoted(text, index, 0);
      push('string', index, quoted.value, quoted.literal);
      index = quoted.end;
    } else if (char === '<' && next === '<' && ((heredocStart.lastIndex = index), heredocStart.test(text))) {
      const heredoc = readHeredoc(text, index);
      push('string', index, heredoc.value, heredoc.literal);
      skipLines(index, heredoc.end);
      index = heredoc.end;
    } else if (identifierStart.test(char)) {
      const start = index;
      while (index < text.length && identifierPart.test(text[index])) index++;
      push('ident', start, text.slice(start, index));
    } else if (char >= '0' && char <= '9') {
      const start = index;
      while (index < text.length && /[\d.eE]/.test(text[index])) index++;
      push('number', start, text.slice(start, index));
    } else {
      push('punct', index, char);
      index++;
    }
  }
  return tokens;
}

// Reads a heredoc from `<<` to its closing marker line; end is the index of that line's break.
function readHeredoc(text: string, start: number): QuotedString {
  heredocStart.lastIndex = start;
  const marker = heredocStart.exec(text)?.[1] ?? '';
  const body: string[] = [];
  let lineEnd = text.indexOf('\n', start);
  while (lineEnd !== -1) {
    const contentStart = lineEnd + 1;
    lineEnd = text.indexOf('\n', contentStart);
    const content = text.slice(contentStart, lineEnd === -1 ? text.length : lineEnd);
    if (content.trim() === marker) break;
    body.push(content);
  }
  const value = body.join('\n');
  return { end: lineEnd === -1 ? text.length : lineEnd, value, literal: !templateMarker.test(value) };
}

const openers: Record<string, string> = { '(': ')', '[': ']', '{': '}' };
const closers = new Set([')', ']', '}']);

function isPunct(token: Token | undefined, text: string): boolean {
  return token?.kind === 'punct' && token.text === text;
}

// Index after an attribute expression: the line break or closing bracket at bracket depth zero.
function expressionEnd(tokens: readonly Token[], start: number, listItem = false): number {
  let depth = 0;
  for (let index = start; index < tokens.length; index++) {
    const token = tokens[index];
    if (token.kind === 'newline' && depth === 0) return index;
    if (token.kind !== 'punct') continue;
    if (listItem && token.text === ',' && depth === 0) return index;
    if (Object.hasOwn(openers, token.text)) depth++;
    else if (closers.has(token.text)) {
      if (depth === 0) return index;
      depth--;
    }
  }
  return tokens.length;
}

// Index after the brace that closes the block opened at start.
function skipBalanced(tokens: readonly Token[], start: number): number {
  let depth = 0;
  for (let index = start; index < tokens.length; index++) {
    if (isPunct(tokens[index], '{')) depth++;
    else if (isPunct(tokens[index], '}') && --depth === 0) return index + 1;
  }
  return tokens.length;
}

interface ParsedValue {
  value: HclValue;
  end: number;
}

function parseValue(tokens: readonly Token[], start: number, nesting = 0): ParsedValue | undefined {
  const token = tokens[start];
  if (!token) return undefined;
  if (token.kind === 'string')
    return { value: { kind: 'string', value: token.text, literal: token.literal }, end: start + 1 };
  if (token.kind === 'number') return { value: { kind: 'number', value: Number(token.text) }, end: start + 1 };
  if (isPunct(token, '-') && tokens[start + 1]?.kind === 'number')
    return { value: { kind: 'number', value: -Number(tokens[start + 1].text) }, end: start + 2 };
  if (token.kind === 'ident' && (token.text === 'true' || token.text === 'false'))
    return { value: { kind: 'bool', value: token.text === 'true' }, end: start + 1 };
  if (!isPunct(token, '[')) return undefined;
  const items: HclValue[] = [];
  let index = start + 1;
  while (index < tokens.length) {
    if (isPunct(tokens[index], ']')) return { value: { kind: 'list', items }, end: index + 1 };
    const item = nesting < maxNesting ? parseValue(tokens, index, nesting + 1) : undefined;
    if (item && (isPunct(tokens[item.end], ',') || isPunct(tokens[item.end], ']'))) {
      items.push(item.value);
      index = item.end;
    } else {
      // A reference, function call or conditional is opaque only up to the next top-level comma.
      const end = expressionEnd(tokens, index, true);
      if (end === index || end === tokens.length) return undefined;
      items.push(opaque);
      index = end;
    }
    if (isPunct(tokens[index], ',')) index++;
    else if (!isPunct(tokens[index], ']')) return undefined;
  }
  return undefined;
}

function valueOf(tokens: readonly Token[]): HclValue {
  const parsed = parseValue(tokens, 0);
  return parsed && parsed.end === tokens.length ? parsed.value : opaque;
}

interface ParsedBody {
  attributes: Map<string, HclAttribute>;
  blocks: HclBlock[];
  end: number;
}

function parseBody(tokens: readonly Token[], start: number, nesting: number): ParsedBody {
  const attributes = new Map<string, HclAttribute>();
  const blocks: HclBlock[] = [];
  let index = start;
  while (index < tokens.length) {
    const token = tokens[index];
    if (token.kind === 'newline') {
      index++;
      continue;
    }
    if (isPunct(token, '}')) {
      if (nesting > 0) return { attributes, blocks, end: index + 1 };
      index++;
      continue;
    }
    if (token.kind === 'ident' && isPunct(tokens[index + 1], '=') && !isPunct(tokens[index + 2], '=')) {
      const end = expressionEnd(tokens, index + 2);
      const value = valueOf(tokens.slice(index + 2, end).filter(({ kind }) => kind !== 'newline'));
      attributes.set(token.text, { name: token.text, line: token.line, column: token.column, value });
      index = end;
      continue;
    }
    let labelEnd = index + 1;
    while (tokens[labelEnd]?.kind === 'string' || tokens[labelEnd]?.kind === 'ident') labelEnd++;
    if (token.kind === 'ident' && isPunct(tokens[labelEnd], '{')) {
      const labels = tokens.slice(index + 1, labelEnd).map(({ text }) => text);
      if (nesting >= maxNesting) {
        index = skipBalanced(tokens, labelEnd);
        continue;
      }
      const body = parseBody(tokens, labelEnd + 1, nesting + 1);
      blocks.push({ type: token.text, labels, line: token.line, column: token.column, ...body });
      index = body.end;
      continue;
    }
    // Not an attribute or a block: skip the rest of the line.
    index = Math.max(expressionEnd(tokens, index + 1), index + 1);
  }
  return { attributes, blocks, end: tokens.length };
}

function parseHcl(text: string): HclBlock[] {
  return parseBody(tokenize(text), 0, 0).blocks;
}

export { parseHcl };
export type { HclAttribute, HclBlock, HclValue };
