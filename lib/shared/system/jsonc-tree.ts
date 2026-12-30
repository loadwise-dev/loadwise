// A JSONC document with the offsets of its values, for the files an editor reads with comments and trailing commas
// and that Loadwise edits in place, such as .vscode/tasks.json.
import { maskJsonComments } from './jsonc-config.js';

interface JsoncNode {
  kind: 'object' | 'array' | 'string' | 'other';
  start: number;
  end: number;
  value: unknown;
  /** The properties of an object and the elements of an array, in source order. */
  members: { name?: string; value: JsoncNode }[];
}

// Strings, punctuation, other words, and any character left over, such as the quote of an unfinished string.
const tokens = /"(?:\\[\s\S]|[^"\\\r\n])*"|[{}[\]:,]|[^ \t\r\n{}[\]:,"]+|[^ \t\r\n]/g;

function parseTokens(found: readonly RegExpExecArray[]): JsoncNode {
  let next = 0;
  const peek = () => found[next]?.[0];
  const take = () => {
    const token = found[next++];
    if (!token) throw new SyntaxError('Unexpected end of JSON input');
    return token;
  };
  const expect = (text: string) => {
    if (take()[0] !== text) throw new SyntaxError('Expected ' + text);
  };
  function property(): { name: string; value: JsoncNode } {
    const name: unknown = JSON.parse(take()[0]);
    if (typeof name !== 'string') throw new SyntaxError('Expected a property name');
    expect(':');
    return { name, value: node() };
  }
  function node(): JsoncNode {
    const { 0: text, index: start } = take();
    if (text !== '{' && text !== '[') {
      const value: unknown = JSON.parse(text);
      const kind = typeof value === 'string' ? 'string' : 'other';
      return { kind, start, end: start + text.length, value, members: [] };
    }
    const isObject = text === '{';
    const close = isObject ? '}' : ']';
    const members: JsoncNode['members'] = [];
    while (peek() !== close) {
      members.push(isObject ? property() : { value: node() });
      if (peek() !== close) expect(',');
    }
    const end = take().index + 1;
    const value = isObject
      ? Object.fromEntries(members.map(({ name, value: member }) => [name, member.value]))
      : members.map(({ value: member }) => member.value);
    return { kind: isObject ? 'object' : 'array', start, end, value, members };
  }
  const root = node();
  if (next !== found.length) throw new SyntaxError('Unexpected content after the JSON value');
  return root;
}

/** The document's value, or undefined for invalid JSONC. A file holding only comments reads as an empty object. */
function parseJsonc(source: string): JsoncNode | undefined {
  try {
    // Treat a leading BOM as whitespace without shifting offsets in the original file.
    const masked = maskJsonComments('', source).replace(/^\uFEFF/, ' ');
    const found = [...masked.matchAll(tokens)];
    if (!found.length) return { kind: 'other', start: 0, end: 0, value: {}, members: [] };
    return parseTokens(found);
  } catch {
    return undefined;
  }
}

export { parseJsonc };
export type { JsoncNode };
