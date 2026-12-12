// vue-index-as-key: `<li v-for="(row, index) in rows" :key="index"><input v-model="row.name"></li>`. An index key
// ties each rendered row to its position, so Vue patches rows in place when items are inserted, removed or reordered,
// and form input, bound values and transitions stay with the position. Reported only when the row holds such state.
import ts from 'typescript';
import { unknownVueBinding } from '../../accessibility/template-binding-scope.js';
import { templateDocument } from '../../accessibility/template-elements.js';
import type { MarkupDocument, MarkupElement } from '../../accessibility/markup.js';
import type { Finding } from '../../shared/types.js';
import { isFixedList, isFormControl, isUnusedAlias, splitTopLevel } from './list-identity.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

type Attribute = { name: string; value?: string; start: number; end: number };
type VueLoopScopes = WeakMap<MarkupElement, readonly ReadonlySet<string>[]>;
type ReadAttributes = (element: MarkupElement) => Attribute[];
type Position = (element: MarkupElement, attribute: Attribute) => { line: number; column: number };
type LoopAliases = { item: string; index: string };

const LOOP = /^\s*\(([\s\S]*)\)\s+(?:in|of)\s+(\S[\s\S]*)$/;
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

function readVueNumericConstants(file: string, text: string): Set<string> {
  const numeric = new Set<string>();
  if (!text.includes('v-for') || !text.includes('setup') || !text.includes('<script')) return numeric;
  const setupScripts: (string | undefined)[] = [];
  templateDocument(file, text, 'vue', {
    observers: {
      script(source, attributes) {
        if (!attributes.some(({ name, value }) => name === 'setup' && value.kind === 'static')) return;
        const language = attributes.find(({ name }) => name === 'lang')?.value;
        const external = attributes.some(({ name }) => name === 'src');
        const supported = !language || (language.kind === 'static' && ['js', 'ts'].includes(language.text ?? ''));
        setupScripts.push(external || !supported ? undefined : source);
      },
    },
  });
  if (setupScripts.length !== 1 || !setupScripts[0]) return numeric;
  const script = ts.createSourceFile('setup.ts', setupScripts[0], ts.ScriptTarget.Latest);
  if (script.parseDiagnostics?.length) return numeric;
  for (const statement of script.statements) {
    if (!ts.isVariableStatement(statement) || !hasBitFlag(statement.declarationList.flags, ts.NodeFlags.Const))
      continue;
    for (const { name, initializer } of statement.declarationList.declarations) {
      if (!ts.isIdentifier(name) || !initializer) continue;
      const value = ts.skipOuterExpressions(initializer);
      if (ts.isNumericLiteral(value) && Number.isSafeInteger(Number(value.text))) numeric.add(name.text);
    }
  }
  return numeric;
}

function isObjectLiteralSource(source: string): boolean {
  if (!source.startsWith('{') && !source.startsWith('(')) return false;
  const parsed = ts.createSourceFile('v-for.js', `(${source})`, ts.ScriptTarget.Latest);
  const statement = parsed.statements[0];
  return (
    !parsed.parseDiagnostics?.length &&
    statement !== undefined &&
    ts.isExpressionStatement(statement) &&
    ts.isObjectLiteralExpression(ts.skipOuterExpressions(statement.expression))
  );
}

function loopAliases(
  loop: string | undefined,
  numeric: ReadonlySet<string>,
  ancestors: readonly ReadonlySet<string>[] | undefined,
): LoopAliases | undefined {
  const match = loop && LOOP.exec(loop);
  const aliases = match ? splitTopLevel(match[1]) : undefined;
  if (!match || !aliases || isFixedList(match[2]) || isUnusedAlias(aliases[0])) return;
  const source = match[2].trim();
  if (numeric.has(source) && ancestors && !ancestors.some((scope) => scope.has(source) || scope.has(unknownVueBinding)))
    return;
  if (aliases.length === 3 && IDENTIFIER.test(aliases[2])) return { item: aliases[0], index: aliases[2] };
  if (aliases.length === 2 && INDEX_NAME.test(aliases[1]) && !isObjectLiteralSource(source))
    return { item: aliases[0], index: aliases[1] };
}

// A `v-model` on state indexed by the position, such as `v-model="open[index]"`, follows the index on purpose.
function bindsPositionState(value: string | undefined, { index, item }: LoopAliases): boolean {
  if (!value?.replaceAll(/\s/g, '').includes(`[${index}]`)) return false;
  const parsed = ts.createSourceFile('v-model.js', `(${value})`, ts.ScriptTarget.Latest);
  const statement = parsed.statements[0];
  if (parsed.parseDiagnostics?.length || !statement || !ts.isExpressionStatement(statement)) return false;
  let receiver = ts.skipOuterExpressions(statement.expression);
  let indexed = false;
  while (ts.isPropertyAccessExpression(receiver) || ts.isElementAccessExpression(receiver)) {
    if (ts.isElementAccessExpression(receiver)) {
      const key = ts.skipOuterExpressions(receiver.argumentExpression);
      if (ts.isIdentifier(key) && key.text === index) indexed = true;
    }
    receiver = ts.skipOuterExpressions(receiver.expression);
  }
  return indexed && !(ts.isIdentifier(receiver) && receiver.text === item);
}

function holdsRowState(element: MarkupElement, readAttributes: ReadAttributes, aliases: LoopAliases): boolean {
  if (!element.vuePre && STATEFUL_BUILT_INS.has(element.tagName)) return true;
  const models = element.vuePre ? [] : readAttributes(element).filter(({ name }) => MODEL_BINDING.test(name));
  if (
    models.length === 0
      ? isFormControl(element.tagName)
      : models.some(({ value }) => !bindsPositionState(value, aliases))
  )
    return true;
  return element.children.some((child) => holdsRowState(child, readAttributes, aliases));
}

function* indexKeys(
  elements: readonly MarkupElement[],
  readAttributes: ReadAttributes,
  inTransitionGroup: boolean,
  numeric: ReadonlySet<string>,
  scopes: VueLoopScopes,
): Generator<{ element: MarkupElement; key: Attribute; index: string }> {
  for (const element of elements) {
    if (element.vuePre) continue;
    const attributes = readAttributes(element);
    const loops = attributes.filter(({ name }) => name === 'v-for');
    const keys = attributes.filter(({ name }) => KEY_BINDINGS.has(name));
    const keyIndex = keys.length === 1 ? attributes.indexOf(keys[0]) : -1;
    const hasLaterKeyOverride =
      keyIndex >= 0 &&
      attributes
        .slice(keyIndex + 1)
        .some(({ name }) => name === 'v-bind' || name.startsWith(':[') || name.startsWith('v-bind:['));
    const aliases =
      loops.length === 1 && keys.length === 1 && !hasLaterKeyOverride
        ? loopAliases(loops[0].value, numeric, scopes.get(element))
        : undefined;
    if (
      aliases &&
      keys[0].value?.trim() === aliases.index &&
      (inTransitionGroup || holdsRowState(element, readAttributes, aliases))
    )
      yield { element, key: keys[0], index: aliases.index };
    yield* indexKeys(element.children, readAttributes, TRANSITION_GROUPS.has(element.tagName), numeric, scopes);
  }
}

/** The vue-index-as-key findings of a Vue template. */
function vueIndexKeyFindings(
  document: MarkupDocument,
  readAttributes: ReadAttributes,
  at: Position,
  numeric: ReadonlySet<string>,
  scopes: VueLoopScopes,
): Finding[] {
  return Array.from(indexKeys(document.roots, readAttributes, false, numeric, scopes), ({ element, key, index }) => ({
    file: document.file,
    ...at(element, key),
    ruleId: vueIndexKeyRule,
    message: `This \`v-for\` is keyed by its index \`${index}\`, which ties each row to its position: when items are inserted, removed or reordered, Vue patches the rows in place, so form input, bound values and transitions stay with the position instead of the item. Key it by a stable identifier from the item.`,
  }));
}

export { readVueNumericConstants, vueIndexKeyFindings };
