// Handlebars raw output for template-raw-html-binding: `{{{value}}}` and `{{& value}}`.
import {
  type IncompleteTemplate,
  type RawOutput,
  type TemplateComment,
  unquotedIndexOf,
} from './server-template-text.js';

// What follows `{{` (after optional `~` whitespace control): a comment, a triple-stash or an ampersand tag.
const tagHeader = /\{\{~?([!{&]?)/y;
const longCommentEnd = /--~?\}\}/g;
const rawBlockMarker = /\{\{\{\{(?:\/([^{}\s]+)\}\}\}\}|(?!\/))/g;
const simpleRawBlockName = /^\s*([\w$-]+)(?=\s|$)/;
const tripleStashEnd = /\}~?\}\}/y;

function isEscaped(text: string, open: number): boolean {
  let backslashes = 0;
  while (text[open - 1 - backslashes] === '\\') backslashes++;
  return backslashes % 2 === 1;
}

function regexEnd(pattern: RegExp, text: string, from: number): number {
  pattern.lastIndex = from;
  const match = pattern.exec(text);
  return match ? match.index + match[0].length : -1;
}

function endAfter(text: string, closer: string, from: number): number {
  const close = text.indexOf(closer, from);
  return close < 0 ? -1 : close + closer.length;
}

// The end of a `{{{{name}}}}` raw block, whose content Handlebars copies verbatim up to `{{{{/name}}}}`.
function rawBlockTagEnd(text: string, open: number): number {
  const header = unquotedIndexOf(text, '}}}}', open + 4);
  if (header < 0) return -1;

  const name = simpleRawBlockName.exec(text.slice(open + 4, header))?.[1];
  rawBlockMarker.lastIndex = header + 4;
  let depth = 1;
  for (const marker of text.matchAll(rawBlockMarker)) {
    if (marker[1] === undefined) depth++;
    else if (--depth === 0) {
      // Handlebars checks the outer name and treats inner raw delimiters as literal content.
      return name === undefined || name === marker[1] ? marker.index + marker[0].length : -1;
    }
  }
  return -1;
}

// The `}` that starts a `}}}` (or `}~}}`) closer outside quoted helper arguments.
function tripleStashClose(text: string, from: number): number {
  for (let close = unquotedIndexOf(text, '}', from); close >= 0; close = unquotedIndexOf(text, '}', close + 1)) {
    tripleStashEnd.lastIndex = close;
    if (tripleStashEnd.test(text)) return close;
  }
  return -1;
}

const outputExpression = (body: string) => body.replace(/^~/, '').replace(/~$/, '').trim();

// Reads the tag at `open`, adds it to `outputs` when it is raw, and returns where scanning resumes (-1 at a
// tag that never closes, which Handlebars rejects).
function readTag(text: string, open: number, outputs: RawOutput[], onComment?: TemplateComment): number {
  // `\{{` makes the text up to the next `{{` literal.
  if (isEscaped(text, open)) return open + 2;
  if (text.startsWith('{{{{', open)) return rawBlockTagEnd(text, open);
  tagHeader.lastIndex = open;
  const kind = tagHeader.exec(text)?.[1] ?? '';
  const bodyStart = tagHeader.lastIndex;
  if (kind === '!') {
    const end = text.startsWith('--', bodyStart)
      ? regexEnd(longCommentEnd, text, bodyStart)
      : endAfter(text, '}}', bodyStart);
    if (end >= 0) onComment?.(open, end);
    return end;
  }
  if (kind === '{') {
    const close = tripleStashClose(text, bodyStart);
    if (close < 0) return -1;
    outputs.push({ offset: open, expression: outputExpression(text.slice(bodyStart, close)) });
    return regexEnd(tripleStashEnd, text, close);
  }
  const close = unquotedIndexOf(text, '}}', bodyStart);
  if (close >= 0 && kind === '&')
    outputs.push({ offset: open, expression: outputExpression(text.slice(bodyStart, close)) });
  return close < 0 ? -1 : close + 2;
}

// One forward pass, the way Handlebars' lexer reads: a comment or raw block hides any tag-shaped text inside
// it, and a quoted helper argument may hold braces without closing its tag.
function readHandlebars(text: string, onComment?: TemplateComment, onIncomplete?: IncompleteTemplate): RawOutput[] {
  const outputs: RawOutput[] = [];
  for (let open = text.indexOf('{{'); open >= 0;) {
    const resume = readTag(text, open, outputs, onComment);
    if (resume < 0) {
      onIncomplete?.(open);
      break;
    }
    open = text.indexOf('{{', resume);
  }
  return outputs;
}

export { readHandlebars };
