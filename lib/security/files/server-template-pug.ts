// Pug (and Jade) raw output for template-raw-html-binding: `!=` buffered code and `!{...}` interpolation.
import { closingQuote, type RawOutput } from './server-template-text.js';

// Control-flow and structure lines hold JavaScript or names, not template text.
const pugCodeKeyword =
  /^(?:append|block|case|default|doctype|each|else|extends|for|if|include|mixin|prepend|unless|when|while)\b/;
// Pug's lexer reads a tag name as `\w(?:[-:\w]*\w)?`, so `li: a` is block expansion, not a tag named `li:`.
const pugTagName = /(?:[A-Za-z](?:[\w:-]*\w)?)?/y;
const pugClassOrId = /(?:[.#][\w-]+)+/y;
const attributesCall = '&attributes';
const blockExpansion = /:[ \t]+/y;

// Lines more indented than a comment, `-` code block, `:filter` or `tag.` block belong to it. Only buffered
// `//` comments and `tag.` text blocks interpolate (Pug's lexer turns interpolation off for `//-`, filters and code).
interface BlockOwner {
  indent: number;
  readsInterpolation: boolean;
}

interface TagLine {
  outputs: RawOutput[];
  // Where the tag's line ends, after an attribute list that may run over several lines.
  end: number;
  ownsTextBlock: boolean;
}

// The index of the `}` (or `)`) that closes a bracket opened just before `start`, skipping quoted strings.
function closingBracket(text: string, start: number, open: string, close: string): number {
  let depth = 1;
  let index = start;
  while (index < text.length) {
    const character = text[index];
    if (character === '"' || character === "'" || character === '`') index = closingQuote(text, index);
    else if (character === open) depth++;
    else if (character === close && --depth === 0) return index;
    if (index < 0) return -1;
    index++;
  }
  return -1;
}

// Each `!{` is read once, from after the previous interpolation; an unclosed one ends the line, as Pug
// itself rejects it.
function pugInterpolations(rest: string, restStart: number): RawOutput[] {
  const outputs: RawOutput[] = [];
  let cursor = 0;
  while (cursor < rest.length) {
    const marker = rest.indexOf('!{', cursor);
    if (marker < 0) break;
    cursor = marker + 2;
    if (rest[marker - 1] === '\\') continue;
    const close = closingBracket(rest, cursor, '{', '}');
    if (close < 0) break;
    outputs.push({ offset: restStart + marker, expression: rest.slice(cursor, close).trim() });
    cursor = close + 1;
  }
  return outputs;
}

function lineEnd(text: string, from: number): number {
  const newline = text.indexOf('\n', from);
  return newline < 0 ? text.length : newline;
}

// The end of the tag name, classes, ids and `(...)` attribute lists starting at `start`; -1 when an
// attribute list never closes, which Pug rejects.
function tagPrefixEnd(text: string, start: number): number {
  pugTagName.lastIndex = start;
  let position = start + (pugTagName.exec(text)?.[0].length ?? 0);
  for (;;) {
    pugClassOrId.lastIndex = position;
    const classOrId = pugClassOrId.exec(text);
    if (classOrId) position += classOrId[0].length;
    else if (text[position] === '(' || text.startsWith(`${attributesCall}(`, position)) {
      const open = text.indexOf('(', position);
      const close = closingBracket(text, open + 1, '(', ')');
      if (close < 0) return -1;
      position = close + 1;
    } else return position;
  }
}

// One tag line: `tag!= code`, `tag text !{...}`, `tag: nested` block expansion or a `tag.` text block.
function pugTagLine(text: string, start: number): TagLine | undefined {
  let segmentStart = start;
  let prefixEnd: number;
  for (;;) {
    prefixEnd = tagPrefixEnd(text, segmentStart);
    if (prefixEnd < 0) return undefined;
    blockExpansion.lastIndex = prefixEnd;
    if (prefixEnd === segmentStart || !blockExpansion.test(text)) break;
    segmentStart = blockExpansion.lastIndex;
  }
  const end = lineEnd(text, prefixEnd);
  const rest = text.slice(prefixEnd, end).replace(/\r$/, '');
  const line = { end, ownsTextBlock: false };
  if (/^\.\s*$/.test(rest)) return { ...line, outputs: [], ownsTextBlock: true };
  const bufferedCode = /^!=[ \t]*(\S.*)$/.exec(rest);
  if (bufferedCode) return { ...line, outputs: [{ offset: prefixEnd, expression: bufferedCode[1].trim() }] };
  if (/^!?=/.test(rest)) return { ...line, outputs: [] };
  return { ...line, outputs: pugInterpolations(rest, prefixEnd) };
}

function blockOwner(content: string, indent: number): BlockOwner | undefined {
  if (content.startsWith('//')) return { indent, readsInterpolation: !content.startsWith('//-') };
  return /^(?:-\s*$|:)/.test(content) ? { indent, readsInterpolation: false } : undefined;
}

function readPug(text: string): RawOutput[] {
  const outputs: RawOutput[] = [];
  let owner: BlockOwner | undefined;
  // Lines an attribute list already consumed are not read again.
  let resumeAt = 0;
  for (let lineStart = 0; lineStart < text.length;) {
    const end = lineEnd(text, lineStart);
    const line = text.slice(lineStart, end).replace(/\r$/, '');
    const content = line.trimStart();
    const indent = line.length - content.length;
    const contentStart = lineStart + indent;
    lineStart = end + 1;
    if (!content.trim() || contentStart < resumeAt) continue;
    if (owner && indent > owner.indent) {
      if (owner.readsInterpolation) outputs.push(...pugInterpolations(content, contentStart));
      continue;
    }
    owner = blockOwner(content, indent);
    if (owner || content.startsWith('-') || pugCodeKeyword.test(content)) continue;
    const tagLine = pugTagLine(text, contentStart);
    if (!tagLine) break;
    outputs.push(...tagLine.outputs);
    resumeAt = tagLine.end;
    if (tagLine.ownsTextBlock) owner = { indent, readsInterpolation: true };
  }
  return outputs;
}

export { readPug };
