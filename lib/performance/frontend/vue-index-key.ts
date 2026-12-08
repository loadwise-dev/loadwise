// vue-index-as-key: `<li v-for="(row, index) in rows" :key="index"><input v-model="row.name"></li>`. An index key
// ties each rendered row to its position, so Vue patches rows in place when items are inserted, removed or reordered,
// and form input, bound values and transitions stay with the position. Reported only when the row holds such state.
import type { MarkupDocument, MarkupElement } from '../../accessibility/markup.js';
import type { Finding } from '../../shared/types.js';
import { isFixedList, isFormControl, isUnusedAlias, splitTopLevel } from './list-identity.js';

type Attribute = { name: string; value?: string; start: number; end: number };
type ReadAttributes = (element: MarkupElement) => Attribute[];
type Position = (element: MarkupElement, attribute: Attribute) => { line: number; column: number };

const LOOP = /^\s*\(([\s\S]*)\)\s+(?:in|of)\s+([\s\S]+)$/;
const IDENTIFIER = /^[$A-Z_a-z][$\w]*$/;
// With two aliases the second is the index over an array but the property key over an object, which is stable. Only a
// name that says it is an index is read as one; the third alias (`(value, key, index) in object`) always is.
const INDEX_NAME = /^(?:i|j|idx|index|[$\w]*(?:Index|Idx))$/;
const KEY_BINDINGS: ReadonlySet<string> = new Set([':key', 'v-bind:key']);
// `v-model`, `v-model:title` or `v-model.trim`: a two-way binding on an element or a component.
const MODEL_BINDING = /^v-model(?:[:.]|$)/;
// Built-in elements that keep per-row transition or cached component state.
const STATEFUL_BUILT_INS: ReadonlySet<string> = new Set(['transition', 'Transition', 'keep-alive', 'KeepAlive']);
const TRANSITION_GROUPS: ReadonlySet<string> = new Set(['transition-group', 'TransitionGroup']);

const vueIndexKeyRule = 'vue-index-as-key';

function indexAlias(loop: string | undefined): string | undefined {
  const match = loop && LOOP.exec(loop);
  const aliases = match ? splitTopLevel(match[1]) : undefined;
  if (!match || !aliases || isFixedList(match[2]) || isUnusedAlias(aliases[0])) return;
  if (aliases.length === 3 && IDENTIFIER.test(aliases[2])) return aliases[2];
  if (aliases.length === 2 && INDEX_NAME.test(aliases[1])) return aliases[1];
}

// A `v-model` on state indexed by the position, such as `v-model="open[index]"`, follows the index on purpose.
function bindsPositionState({ name, value }: Attribute, index: string): boolean {
  return MODEL_BINDING.test(name) && Boolean(value?.replaceAll(/\s/g, '').includes(`[${index}]`));
}

function bindsItemState(attribute: Attribute, index: string): boolean {
  return MODEL_BINDING.test(attribute.name) && !bindsPositionState(attribute, index);
}

function holdsRowState(element: MarkupElement, readAttributes: ReadAttributes, index: string): boolean {
  if (STATEFUL_BUILT_INS.has(element.tagName)) return true;
  const attributes = readAttributes(element);
  if (isFormControl(element.tagName) && !attributes.some((attribute) => bindsPositionState(attribute, index)))
    return true;
  if (attributes.some((attribute) => bindsItemState(attribute, index))) return true;
  return element.children.some((child) => holdsRowState(child, readAttributes, index));
}

function* indexKeys(
  elements: readonly MarkupElement[],
  readAttributes: ReadAttributes,
  inTransitionGroup: boolean,
): Generator<{ element: MarkupElement; key: Attribute; index: string }> {
  for (const element of elements) {
    if (element.vuePre) continue;
    const attributes = readAttributes(element);
    const loops = attributes.filter(({ name }) => name === 'v-for');
    const keys = attributes.filter(({ name }) => KEY_BINDINGS.has(name));
    const index = loops.length === 1 && keys.length === 1 ? indexAlias(loops[0].value) : undefined;
    if (
      index &&
      keys[0].value?.trim() === index &&
      (inTransitionGroup || holdsRowState(element, readAttributes, index))
    )
      yield { element, key: keys[0], index };
    yield* indexKeys(element.children, readAttributes, TRANSITION_GROUPS.has(element.tagName));
  }
}

/** The vue-index-as-key findings of a Vue template. */
function vueIndexKeyFindings(document: MarkupDocument, readAttributes: ReadAttributes, at: Position): Finding[] {
  return Array.from(indexKeys(document.roots, readAttributes, false), ({ element, key, index }) => ({
    file: document.file,
    ...at(element, key),
    ruleId: vueIndexKeyRule,
    message: `This \`v-for\` is keyed by its index \`${index}\`, which ties each row to its position: when items are inserted, removed or reordered, Vue patches the rows in place, so form input, bound values and transitions stay with the position instead of the item. Key it by a stable identifier from the item.`,
  }));
}

export { vueIndexKeyFindings };
