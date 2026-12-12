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

// The bracket depth outside strings, read in one pass. The compiler's JSON parser recurses per
// level, so deeper text would exhaust the call stack before conversion starts.
function nestingDepth(text: string): number {
  let depth = 0;
  let deepest = 0;
  let index = 0;
  while (index < text.length) {
    const char = text[index];
    if (char === '"') index = stringClose(text, index);
    else if (char === '{' || char === '[') deepest = Math.max(deepest, ++depth);
    else if (char === '}' || char === ']') depth--;
    index++;
  }
  return deepest;
}

// Index of the quote or line break that ends the JSON string opening at start.
function stringClose(text: string, start: number): number {
  let index = start + 1;
  while (index < text.length && text[index] !== '"' && text[index] !== '\n') index += text[index] === '\\' ? 2 : 1;
  return index;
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
