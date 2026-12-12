// Text scanning shared by the server-template raw output readers. Every helper reads forward only, so a
// malformed template stays linear: a missing closer ends the scan instead of rescanning the rest of the file.

type TemplateComment = (pos: number, end: number) => void;
type IncompleteTemplate = (offset: number) => void;

interface RawOutput {
  offset: number;
  expression: string;
}

interface Delimited {
  offset: number;
  body: string;
  end: number;
}

const quotedString = /'(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*"/g;

// Finds each opener and the first closer after it in one forward pass. Lazy `[\s\S]*?` regexes rescan
// the rest of the file for every unclosed opener, which is quadratic on malformed templates; here a
// missing closer ends the scan, since no later opener of the same kind can be closed either.
function delimited(text: string, opener: RegExp, closer: RegExp): Delimited[] {
  const found: Delimited[] = [];
  opener.lastIndex = 0;
  for (let open = opener.exec(text); open; open = opener.exec(text)) {
    const bodyStart = open.index + open[0].length;
    closer.lastIndex = bodyStart;
    const match = closer.exec(text);
    if (!match) break;
    const end = match.index + match[0].length;
    found.push({ offset: open.index, body: text.slice(bodyStart, match.index), end });
    opener.lastIndex = end;
  }
  return found;
}

// Replaces comments and literal blocks with spaces so offsets and line numbers stay the same.
function blank(text: string, opener: RegExp, closer: RegExp): string {
  let visible = '';
  let copied = 0;
  for (const { offset, end } of delimited(text, opener, closer)) {
    visible += text.slice(copied, offset) + text.slice(offset, end).replaceAll(/[^\n]/g, ' ');
    copied = end;
  }
  return visible + text.slice(copied);
}

// The index of the quote that closes the string opened at `start`, or -1 when it never closes.
function closingQuote(text: string, start: number): number {
  for (let index = start + 1; index < text.length; index++) {
    if (text[index] === '\\') index++;
    else if (text[index] === text[start]) return index;
  }
  return -1;
}

// The index of the first `closer` at or after `start` outside quoted strings, or -1 when there is none
// or a string never closes (the engine rejects both).
function unquotedIndexOf(text: string, closer: string, start: number, quotes = `'"`): number {
  let index = start;
  while (index < text.length) {
    if (text.startsWith(closer, index)) return index;
    if (quotes.includes(text[index])) index = closingQuote(text, index);
    if (index < 0) return -1;
    index++;
  }
  return -1;
}

// String literals are blanked so a `|` inside quotes is not read as a filter.
function withoutStrings(expression: string): string {
  return expression.replaceAll(quotedString, (literal) => ' '.repeat(literal.length));
}

export { blank, closingQuote, delimited, unquotedIndexOf, withoutStrings };
export type { IncompleteTemplate, RawOutput, TemplateComment };
