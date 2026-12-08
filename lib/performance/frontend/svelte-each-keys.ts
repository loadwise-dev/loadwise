// Svelte list identity in .svelte markup:
// - svelte-each-missing-key: `{#each items as item}` without `(key)`
// - svelte-index-as-key: `{#each items as item, i (i)}`
// Svelte updates an unkeyed (or index-keyed) block in place, so a row's form control state, two-way bindings and
// transitions stay with the position instead of the item. Both rules report only blocks whose rows hold such state.
import { walkElements } from '../../accessibility/markup.js';
import type { MarkupElement } from '../../accessibility/markup.js';
import { lineStartOffsets, templateDocument } from '../../accessibility/template-elements.js';
import type { Finding } from '../../shared/types.js';
import { closingBracket, closingQuote, isFixedList, isFormControl, isUnusedAlias } from './list-identity.js';

interface EachHeader {
  list: string;
  /** The item pattern: a name such as `todo`, or a destructuring pattern. */
  item: string;
  index?: string;
  key?: string;
}

interface EachBlock {
  header: EachHeader | undefined;
  start: number;
  bodyStart: number;
  bodyEnd?: number;
}

const IDENTIFIER = /^[$A-Z_a-z][$\w]*/;
const INDEX_ALIAS = /\s*(?:,\s*([$A-Z_a-z][$\w]*))?\s*/y;
// Component instances: `<Row>`, `<ui.Row>`, `<svelte:component this={Row}>`, `<svelte:self>`.
const COMPONENT_TAG = /^(?:[A-Z]|[$\w]+\.|svelte:(?:component|self)$)/;
// `transition:fade`, `in:fly`, `out:fade`: the outgoing row is animated, so it must be the removed item's row.
const TRANSITION_DIRECTIVE = /^(?:transition|in|out):/;
// Two-way bindings of user input on an element, including `contenteditable` content; dimension bindings and
// `bind:this` hold no user state.
const ELEMENT_INPUT_BINDING = /^bind:(?:value|checked|group|files|open|indeterminate|innerHTML|innerText|textContent)$/;

const missingKeyRule = 'svelte-each-missing-key';
const indexKeyRule = 'svelte-index-as-key';

// The ` as ` that ends the list expression: the last one outside brackets and strings.
function listEnd(body: string): { listEnd: number; aliasStart: number } | undefined {
  let found: { listEnd: number; aliasStart: number } | undefined;
  const separator = /\sas\s+/y;
  for (let index = 0; index < body.length; index++) {
    const character = body[index];
    if ('([{\'"`'.includes(character)) {
      const end = '([{'.includes(character) ? closingBracket(body, index) : closingQuote(body, index);
      if (end === -1) return undefined;
      index = end - 1;
      continue;
    }
    separator.lastIndex = index;
    if (separator.test(body)) found = { listEnd: index, aliasStart: separator.lastIndex };
  }
  return found;
}

// `items as item`, `items as { id, name }, i` or `items as item, i (item.id)`; undefined for shapes it cannot read.
function parseEachHeader(content: string): EachHeader | undefined {
  const body = /^#each\s+([\s\S]*)$/.exec(content)?.[1];
  const split = body && listEnd(body);
  if (!body || !split) return;
  const rest = body.slice(split.aliasStart);
  const patternEnd = '{['.includes(rest[0]) ? closingBracket(rest, 0) : (IDENTIFIER.exec(rest)?.[0].length ?? -1);
  if (patternEnd <= 0) return;
  INDEX_ALIAS.lastIndex = patternEnd;
  const index = INDEX_ALIAS.exec(rest)?.[1];
  const keyStart = INDEX_ALIAS.lastIndex;
  const list = body.slice(0, split.listEnd).trim();
  const item = rest.slice(0, patternEnd);
  if (keyStart === rest.length) return { list, item, index };
  if (rest[keyStart] !== '(') return;
  const keyEnd = closingBracket(rest, keyStart);
  if (keyEnd === -1 || rest.slice(keyEnd).trim()) return;
  return { list, item, index, key: rest.slice(keyStart + 1, keyEnd - 1).trim() };
}

// The `{#each}` blocks with the span of their rows: up to `{:else}` (shown for an empty list) or `{/each}`.
function eachBlocks(tags: readonly { content: string; start: number; end: number }[]): EachBlock[] {
  const blocks: EachBlock[] = [];
  const open: { name: string; block?: EachBlock }[] = [];
  for (const { content, start, end } of tags) {
    const marker = /^([#:/])(\w+)/.exec(content);
    if (!marker) continue;
    const [, prefix, name] = marker;
    if (prefix === '#') {
      const block = name === 'each' ? { header: parseEachHeader(content), start, bodyStart: end } : undefined;
      if (block) blocks.push(block);
      open.push({ name, block });
    } else if (prefix === ':') {
      const block = open.at(-1)?.block;
      if (block) block.bodyEnd ??= start;
    } else if (open.at(-1)?.name === name) {
      const block = open.pop()?.block;
      if (block) block.bodyEnd ??= start;
    }
  }
  return blocks;
}

function attributeValueEnd(text: string, from: number): number {
  let index = from;
  while (index < text.length && /\s/.test(text[index])) index++;
  const quote = text[index] === '"' || text[index] === "'" ? text[index++] : undefined;
  for (; index < text.length; index++) {
    const character = text[index];
    if (quote ? character === quote : /[\s>]/.test(character) || text.startsWith('/>', index))
      return quote ? index + 1 : index;
    if (character !== '{') continue;
    const end = closingBracket(text, index);
    if (end === -1) return -1;
    index = end - 1;
  }
  return -1;
}

// Reads the attribute names of the opening tag at `start`, skipping complete values and shorthand bindings.
function rawAttributeNames(text: string, start: number): string[] {
  const names: string[] = [];
  let index = start + 1;
  while (index < text.length && !/[\s/>]/.test(text[index])) index++;
  while (index < text.length) {
    const character = text[index];
    if (character === '>') break;
    if (/[\s/]/.test(character)) index++;
    else if (character === '{' || character === '=') {
      const end = character === '{' ? closingBracket(text, index) : attributeValueEnd(text, index + 1);
      if (end === -1) break;
      index = end;
    } else {
      const name = /[^\s=/>"'{]+/y;
      name.lastIndex = index;
      names.push(name.exec(text)?.[0] ?? '');
      index = Math.max(name.lastIndex, index + 1);
    }
  }
  return names;
}

// A form control, a transition, or a two-way binding: user input on an element, or any `bind:` prop of a component.
function holdsRowState(element: MarkupElement, offset: number, text: string): boolean {
  if (isFormControl(element.tagName)) return true;
  const isComponent = COMPONENT_TAG.test(element.tagName);
  return rawAttributeNames(text, offset).some(
    (name) =>
      TRANSITION_DIRECTIVE.test(name) ||
      ELEMENT_INPUT_BINDING.test(name) ||
      (isComponent && name.startsWith('bind:') && name !== 'bind:this'),
  );
}

function blockFinding(block: EachBlock, at: Pick<Finding, 'file' | 'line' | 'column'>): Finding | undefined {
  const { header } = block;
  if (!header || isFixedList(header.list) || isUnusedAlias(header.item)) return;
  if (header.key === undefined) {
    return {
      ...at,
      ruleId: missingKeyRule,
      message:
        'This `{#each}` block has no key, so when items are inserted, removed or reordered Svelte updates the rows in place: form input, bound values and transitions stay with the position instead of the item. Key it by a stable identifier, as in `{#each items as item (item.id)}`.',
    };
  }
  if (header.index === undefined || header.key !== header.index) return;
  return {
    ...at,
    ruleId: indexKeyRule,
    message: `This \`{#each}\` block is keyed by its index \`${header.index}\`, which ties each row to its position, the same as no key: when items are inserted, removed or reordered, form input, bound values and transitions stay with the position instead of the item. Key it by a stable identifier from the item, such as \`(item.id)\`.`,
  };
}

/** The svelte-each-missing-key and svelte-index-as-key findings of one .svelte file. */
function svelteEachFindings(file: string, text: string): Finding[] {
  const tags: { content: string; start: number; end: number }[] = [];
  const document = templateDocument(file, text, 'svelte', { observers: { svelteTag: (tag) => tags.push(tag) } });
  const blocks = eachBlocks(tags);
  if (!blocks.length) return [];
  const starts = lineStartOffsets(text);
  const statefulOffsets = Array.from(walkElements(document.roots), (element) => ({
    element,
    offset: starts[element.line - 1] + element.column - 1,
  }))
    .filter(({ element, offset }) => holdsRowState(element, offset, text))
    .map(({ offset }) => offset)
    .sort((left, right) => left - right);
  let statefulIndex = 0;
  let lineIndex = 0;
  return blocks.flatMap((block) => {
    const bodyEnd = block.bodyEnd ?? text.length;
    // Blocks are in opening order. A control before this body cannot qualify for any later block.
    while (statefulIndex < statefulOffsets.length && statefulOffsets[statefulIndex] < block.bodyStart) statefulIndex++;
    const nextStatefulOffset = statefulOffsets[statefulIndex];
    if (nextStatefulOffset === undefined || nextStatefulOffset >= bodyEnd) return [];
    while (lineIndex < starts.length - 1 && starts[lineIndex + 1] <= block.start) lineIndex++;
    const finding = blockFinding(block, { file, line: lineIndex + 1, column: block.start - starts[lineIndex] + 1 });
    return finding ? [finding] : [];
  });
}

export { svelteEachFindings };
