// Shared pieces of the template list-identity rules (svelte-each-missing-key, svelte-index-as-key, vue-index-as-key,
// angular-track-by-index): reading loop headers and recognizing lists whose position is their identity. The rules
// report only rows holding state the DOM keeps per row: form controls, two-way bindings and transitions. Components
// alone do not count, since most rendered in lists are presentational.

const OPENERS: Readonly<Record<string, string>> = { '(': ')', '[': ']', '{': '}' };
const LITERAL_ITEM = /^(?:'[^']*'|"[^"]*"|-?\d+(?:\.\d+)?|true|false)$/;
// `{ length: n }`, `Array(n)`, `Array.from({ length: n })` or `5`: a range of positions, whose index is the identity.
const RANGE = /^(?:\{\s*length\s*:|(?:new\s+)?Array\s*\(|Array\.from\s*\(\s*\{\s*length\s*:|\d+$)/;
// Form controls keep what the user typed, checked or focused in the DOM node itself.
const FORM_CONTROLS: ReadonlySet<string> = new Set(['input', 'select', 'textarea']);

/** A literal array or a range of positions: lists whose rows keep their identity whatever the key. */
function isFixedList(expression: string): boolean {
  const list = expression.trim();
  if (!list.startsWith('[') || !list.endsWith(']')) return RANGE.test(list);
  // Split once so spacing between elements is never reconsidered by the literal matcher.
  const items = splitTopLevel(list.slice(1, -1));
  if (!items) return false;
  if (items.at(-1) === '') items.pop();
  return items.every((item) => LITERAL_ITEM.test(item));
}

/** `_` or `_row`: a loop variable named as unused, so the row has no item identity to key by but its position. */
function isUnusedAlias(name: string): boolean {
  return name.startsWith('_');
}

function isFormControl(tagName: string): boolean {
  return FORM_CONTROLS.has(tagName);
}

/**
 * The offset just past the bracket closing the one at `open`, skipping string literals; -1 when it never closes or
 * the brackets do not pair up.
 */
function closingBracket(text: string, open: number): number {
  const expected: string[] = [];
  let quote = '';
  for (let index = open; index < text.length; index++) {
    const character = text[index];
    if (quote) {
      if (character === '\\') index++;
      else if (character === quote) quote = '';
    } else if (character === '"' || character === "'" || character === '`') quote = character;
    else if (OPENERS[character]) expected.push(OPENERS[character]);
    else if (')]}'.includes(character)) {
      if (expected.pop() !== character) return -1;
      if (!expected.length) return index + 1;
    }
  }
  return -1;
}

/** The parts of `text` between top-level commas, outside brackets and string literals; undefined when unbalanced. */
function splitTopLevel(text: string, separator = ','): string[] | undefined {
  const parts: string[] = [];
  let start = 0;
  let index = 0;
  while (index < text.length) {
    const character = text[index];
    if (OPENERS[character] || character === '"' || character === "'" || character === '`') {
      const end = OPENERS[character] ? closingBracket(text, index) : closingQuote(text, index);
      if (end === -1) return undefined;
      index = end;
      continue;
    }
    if (character === separator) {
      parts.push(text.slice(start, index).trim());
      start = index + 1;
    }
    index++;
  }
  parts.push(text.slice(start).trim());
  return parts;
}

function closingQuote(text: string, open: number): number {
  for (let index = open + 1; index < text.length; index++) {
    if (text[index] === '\\') index++;
    else if (text[index] === text[open]) return index + 1;
  }
  return -1;
}

export { closingBracket, closingQuote, isFixedList, isFormControl, isUnusedAlias, splitTopLevel };
