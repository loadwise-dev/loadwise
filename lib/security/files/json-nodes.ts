// Reads a JSON configuration file (vercel.json, package.json) into plain values that keep the line
// of each string. The TypeScript JSON parser tolerates comments and recovers from syntax errors.
import ts from 'typescript';

// The configuration these checks read is a few levels deep. A file nested deeper than this is
// skipped, which keeps the recursive parser off the call stack limit.
const maxDepth = 64;

type JsonValue =
  | { kind: 'object'; entries: ReadonlyMap<string, JsonValue> }
  | { kind: 'array'; items: readonly JsonValue[] }
  | { kind: 'string'; value: string; line: number; column: number }
  | { kind: 'other' };

const other: JsonValue = { kind: 'other' };

// The bracket depth outside strings and comments, read in one pass. The compiler's JSON parser
// recurses per level, so deeper text would exhaust the call stack before conversion starts. The
// parser also accepts comments and single-quoted strings, so brackets inside them are skipped, and
// the depth never drops below zero so leading closers cannot cancel the openers that follow.
function nestingDepth(text: string): number {
  let depth = 0;
  let deepest = 0;
  let index = 0;
  while (index < text.length) {
    const char = text[index];
    if (char === '"' || char === "'") index = stringClose(text, index, char);
    else if (text.startsWith('//', index)) index = lineEnd(text, index);
    else if (text.startsWith('/*', index)) index = blockCommentEnd(text, index);
    else if (char === '{' || char === '[') deepest = Math.max(deepest, ++depth);
    else if (char === '}' || char === ']') depth = Math.max(0, depth - 1);
    index++;
  }
  return deepest;
}

// Index of the quote or line break that ends the string opening at start.
function stringClose(text: string, start: number, quote: string): number {
  let index = start + 1;
  while (index < text.length && text[index] !== quote && text[index] !== '\n') index += text[index] === '\\' ? 2 : 1;
  return index;
}

// Index of the line break that ends the line comment opening at start.
function lineEnd(text: string, start: number): number {
  let end = start;
  while (end < text.length && !/[\n\r\u2028\u2029]/.test(text[end])) end++;
  return end;
}

// Index of the last character of the block comment opening at start.
function blockCommentEnd(text: string, start: number): number {
  const end = text.indexOf('*/', start + 2);
  return end === -1 ? text.length : end + 1;
}

function parseJsonValue(fileName: string, text: string): JsonValue {
  if (nestingDepth(text) > maxDepth) return other;
  const source = ts.parseJsonText(fileName, text);
  function convert(node: ts.Expression): JsonValue {
    if (ts.isObjectLiteralExpression(node)) {
      const entries = new Map<string, JsonValue>();
      for (const property of node.properties) {
        if (
          !ts.isPropertyAssignment(property) ||
          !(ts.isStringLiteral(property.name) || ts.isIdentifier(property.name))
        )
          continue;
        if (!entries.has(property.name.text)) entries.set(property.name.text, convert(property.initializer));
      }
      return { kind: 'object', entries };
    }
    if (ts.isArrayLiteralExpression(node))
      return { kind: 'array', items: node.elements.map((element) => convert(element)) };
    if (ts.isStringLiteral(node)) {
      const { line, character } = source.getLineAndCharacterOfPosition(node.getStart(source));
      return { kind: 'string', value: node.text, line: line + 1, column: character + 1 };
    }
    return other;
  }
  const [statement] = source.statements;
  return statement && ts.isExpressionStatement(statement) ? convert(statement.expression) : other;
}

function member(value: JsonValue | undefined, key: string): JsonValue | undefined {
  return value?.kind === 'object' ? value.entries.get(key) : undefined;
}

function itemsOf(value: JsonValue | undefined): readonly JsonValue[] {
  return value?.kind === 'array' ? value.items : [];
}

function stringOf(value: JsonValue | undefined) {
  return value?.kind === 'string' ? value : undefined;
}

export { itemsOf, member, parseJsonValue, stringOf };
