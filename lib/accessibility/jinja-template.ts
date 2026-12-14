const jinjaHtmlFile = /\.html?\.(?:jinja|jinja2|j2)$/i;
const blockStarts: ReadonlySet<string> = new Set([
  'if',
  'for',
  'block',
  'macro',
  'call',
  'filter',
  'with',
  'autoescape',
  'trans',
]);
const simpleTags: ReadonlySet<string> = new Set(['include', 'import', 'from', 'do', 'break', 'continue', 'extends']);
const rawTextTagPattern = /<(\/?)(script|style|textarea|title)(?=[\s/>])/gi;

function hasUnbalancedRawTextTag(slice: string): boolean {
  const depth = new Map<string, number>();
  for (const match of slice.matchAll(rawTextTagPattern)) {
    const isClose = match[1] === '/';
    const name = match[2].toLowerCase();
    const next = (depth.get(name) ?? 0) + (isClose ? -1 : 1);
    if (next < 0) return true;
    depth.set(name, next);
  }
  for (const count of depth.values()) {
    if (count !== 0) return true;
  }
  return false;
}

function insideTagName(text: string, start: number): boolean {
  let index = start;
  while (index > 0 && /[\w:-]/.test(text[index - 1])) index--;
  return index > 0 && (text[index - 1] === '<' || (index > 1 && text[index - 2] === '<' && text[index - 1] === '/'));
}

function tagEnd(text: string, start: number, closer: string): number {
  let quote = '';
  let braces = 0;
  for (let index = start; index < text.length; index++) {
    const character = text[index];
    if (quote) {
      if (character === '\\') index++;
      else if (character === quote) quote = '';
    } else if (braces === 0 && text.startsWith(closer, index)) return index + closer.length;
    else if (character === '"' || character === "'") quote = character;
    else if (character === '{') braces++;
    else if (character === '}' && braces) braces--;
  }
  return -1;
}

interface MaskState {
  readonly text: string;
  readonly pieces: string[];
  readonly blocks: string[];
  cursor: number;
  blockStart: number;
  /** Where the first `{% extends %}` starts. */
  extendsStart?: number;
}

function appendMasked(state: MaskState, start: number, end: number, opening: string, closing: string): void {
  state.pieces.push(
    state.text.slice(state.cursor, start),
    opening,
    state.text.slice(start + 2, end - 2).replaceAll(/[^\r\n]/g, ' '),
    closing,
  );
  state.cursor = end;
}

function handleJinjaStatement(state: MaskState, start: number, end: number): number | undefined {
  const directive = state.text
    .slice(start + 2, end - 2)
    .replace(/^[+-]/, '')
    .trimStart();
  const name = /^[a-z][a-z0-9_]*/.exec(directive)?.[0];
  if (name === 'raw') {
    const rawEnd = /\{%[+-]?\s*endraw\s*[+-]?%\}/g;
    rawEnd.lastIndex = end;
    if (!rawEnd.exec(state.text)) return undefined;
    const rawEndIndex = rawEnd.lastIndex;
    if (!state.blocks.length) {
      if (hasUnbalancedRawTextTag(state.text.slice(start, rawEndIndex))) return undefined;
      appendMasked(state, start, rawEndIndex, '{%', '%}');
    }
    return rawEndIndex;
  }
  // A block capture may pass keyword arguments to a filter after the pipe.
  if (name && (blockStarts.has(name) || (name === 'set' && !/^set[^|]*=/.test(directive)))) {
    if (!state.blocks.length) state.blockStart = start;
    state.blocks.push(name);
    return end;
  }
  if (name?.startsWith('end')) {
    if (state.blocks.pop() !== name.slice(3)) return undefined;
    if (!state.blocks.length) {
      if (hasUnbalancedRawTextTag(state.text.slice(state.blockStart, end))) return undefined;
      appendMasked(state, state.blockStart, end, '{%', '%}');
    }
    return end;
  }
  if (name && (simpleTags.has(name) || name === 'set')) return handleSimpleTag(state, name, start, end);
  return continuesOpenBlock(name, state.blocks) ? end : undefined;
}

function handleSimpleTag(state: MaskState, name: string, start: number, end: number): number {
  if (name === 'extends') state.extendsStart ??= start;
  if (!state.blocks.length) appendMasked(state, start, end, '{%', '%}');
  return end;
}

// `else`/`elif` inside any open block, `pluralize` inside `trans`.
function continuesOpenBlock(name: string | undefined, blocks: readonly string[]): boolean {
  if (name === 'pluralize') return blocks.at(-1) === 'trans';
  return (name === 'else' || name === 'elif') && blocks.length > 0;
}

/** Preserves UTF-16 offsets and line breaks while removing template-only text from the HTML tokenizer's input. */
function maskJinja(text: string): string | undefined {
  const tag = /\{([{%#])/g;
  const state: MaskState = { text, pieces: [], blocks: [], cursor: 0, blockStart: 0 };
  for (let match = tag.exec(text); match; match = tag.exec(text)) {
    const start = match.index;
    const kind = match[1];
    const closing = kind === '{' ? '}}' : kind + '}';
    const end =
      kind === '#'
        ? ((i) => (i < 0 ? -1 : i + closing.length))(text.indexOf(closing, tag.lastIndex))
        : tagEnd(text, tag.lastIndex, closing);
    if (end < 0) return;
    if (kind !== '%') {
      if (kind === '#' && insideTagName(text, start)) return;
      if (!state.blocks.length) appendMasked(state, start, end, match[0], closing);
      tag.lastIndex = end;
      continue;
    }
    const next = handleJinjaStatement(state, start, end);
    if (next === undefined) return;
    tag.lastIndex = next;
  }
  if (state.blocks.length) return;
  const masked = state.pieces.join('') + text.slice(state.cursor);
  // A child template renders its parent with the child's blocks filled in; its own markup after `{% extends %}` is
  // not output outside those blocks, which stay masked like any other block.
  if (state.extendsStart === undefined) return masked;
  return masked.slice(0, state.extendsStart) + masked.slice(state.extendsStart).replaceAll(/[^\r\n]/g, ' ');
}

export { jinjaHtmlFile, maskJinja };
