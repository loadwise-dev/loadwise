import { walkElements } from '../../accessibility/markup.js';
import { readVueTemplate, withReviewedReasons } from '../../accessibility/template-file.js';
import { templateDocument } from '../../accessibility/template-elements.js';
import type { MarkupDocument, MarkupElement } from '../../accessibility/markup.js';
import type { Finding } from '../../shared/types.js';
import { readVueNumericConstants, vueIndexKeyFindings } from './vue-index-key.js';

type Attribute = { name: string; value?: string; start: number; end: number };

const member = /^([$\w]+)\.([$A-Z_a-z][$\w]*)$/;
const vueAlias =
  /^\s*(?:\(\s*([$A-Z_a-z][$\w]*)(?:\s*,\s*[$A-Z_a-z][$\w]*){0,2}\s*\)|([$A-Z_a-z][$\w]*))\s+(?:in|of)\s+\S/;
const angularAlias = /^\s*let\s+([$A-Z_a-z][$\w]*)\s+of\s+([$A-Z_a-z][$\w]*)(?=\s*(?:;|$))/;
const vueIdBindings = new Set([':id', 'v-bind:id']);
const angularAttributeIdBindings = new Set(['[attr.id]']);
const angularIdBindings = new Set(['[id]', ...angularAttributeIdBindings]);

function openingAttributes(document: MarkupDocument, element: MarkupElement, starts: number[]): Attribute[] {
  const start = starts[element.line - 1] + element.column - 1;
  const text = document.text;
  const tag = /<[\w:.-]+/y;
  tag.lastIndex = start;
  if (!tag.exec(text)) return [];
  const attribute = /\s+([^\s"'<>/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>\x60]+)))?/y;
  attribute.lastIndex = tag.lastIndex;
  const attributes: Attribute[] = [];
  for (let match = attribute.exec(text); match; match = attribute.exec(text)) {
    attributes.push({
      name: match[1],
      value: match[2] ?? match[3] ?? match[4],
      start: match.index + match[0].length - match[0].trimStart().length,
      end: attribute.lastIndex,
    });
  }
  const end = attributes.at(-1)?.end ?? tag.lastIndex;
  return /^\s*\/?>/.test(text.slice(end, end + 100)) ? attributes : [];
}

type ReadAttributes = (element: MarkupElement) => Attribute[];

// The Vue rules each read every opening tag, so parse each one once per scan.
function attributeReader(document: MarkupDocument, starts: number[]): ReadAttributes {
  const parsed = new WeakMap<MarkupElement, Attribute[]>();
  return (element) => {
    let attributes = parsed.get(element);
    if (!attributes) {
      attributes = openingAttributes(document, element, starts);
      parsed.set(element, attributes);
    }
    return attributes;
  };
}

function explicitIdentity(attributes: Attribute[], names: ReadonlySet<string>, alias: string | undefined) {
  if (!alias) return;
  const ids = attributes.filter(({ name }) => names.has(name));
  const binding = ids.length === 1 && ids[0].value?.trim();
  const match = binding && member.exec(binding);
  if (match && match[1] === alias) return { binding: match[0], property: match[2] };
}

function lineStarts(text: string): number[] {
  return [0, ...Array.from(text.matchAll(/\r\n|\r|\n/g), (match) => match.index + match[0].length)];
}

function* vueLoops(
  elements: readonly MarkupElement[],
  readAttributes: ReadAttributes,
  starts: number[],
): Generator<{
  line: number;
  column: number;
  preview?: { binding: string; end: number };
}> {
  for (const element of elements) {
    if (element.vuePre) continue;
    const attributes = readAttributes(element);
    const loops = attributes.filter(({ name }) => name === 'v-for');
    const hasKey = attributes.some(({ name }) => name === 'key' || /^(?::|v-bind:)key(?:\.|$)/.test(name));
    const mayBindKey = attributes.some(({ name }) => /^v-bind(?:\.|$)|^(?::|v-bind:)\[/.test(name));
    if (loops.length === 1 && !hasKey && !mayBindKey) {
      const [loop] = loops;
      const match = loop.value && vueAlias.exec(loop.value);
      const identity =
        element.isIntrinsic &&
        element.tagName !== 'template' &&
        element.tagName !== 'component' &&
        !element.hasSpreadAttributes &&
        match &&
        explicitIdentity(attributes, vueIdBindings, match[1] ?? match[2]);
      let line = element.line;
      while (starts[line] !== undefined && starts[line] <= loop.start) line++;
      yield {
        line,
        column: loop.start - starts[line - 1] + 1,
        preview: identity ? { binding: identity.binding, end: loop.end } : undefined,
      };
    }
    yield* vueLoops(element.children, readAttributes, starts);
  }
}

// The left side of `v-for`: `item`, `(item, index)`, `{ id, name }` or `({ id }, index)`.
const vueLoopTarget = /^\s*(\([^)]*\)|\{[^}]*\}|\[[^\]]*\]|[$A-Z_a-z][$\w]*)\s+(?:in|of)\s/;
// A binding name, not a destructured property key (`{ id: key }` binds `key`).
const bindingName = /(?<![$\w])[$A-Z_a-z][$\w]*(?![$\w])(?!\s*:)/g;
const quotedText = /'(?:\\[\s\S]|[^'\\])*'|"(?:\\[\s\S]|[^"\\])*"|`(?:\\[\s\S]|[^`\\])*`/g;
// A destructuring default such as `= fallback` in `{ id: rowId = fallback }`: it reads a name and binds none.
const destructuringDefault = /=[^,)\]}]*/g;
// The parameters of an arrow callback: `item =>` or `(item, index) =>`.
const arrowParameters = /(\([^()]*\)|(?<![$\w])[$A-Z_a-z][$\w]*)\s*=>/g;

// Angular and Vue use the same delimiters. Stop at an unmatched opening instead of retrying every later opening.
export function interpolationExpressions(markup: string): string[] {
  const expressions: string[] = [];
  let start = markup.indexOf('{{');
  while (start !== -1) {
    const end = markup.indexOf('}}', start + 2);
    if (end === -1) break;
    expressions.push(markup.slice(start + 2, end));
    start = markup.indexOf('{{', end + 2);
  }
  return expressions;
}

function attributePosition(element: MarkupElement, attribute: Attribute, starts: number[]) {
  let line = element.line;
  while (starts[line] !== undefined && starts[line] <= attribute.start) line++;
  return { line, column: attribute.start - starts[line - 1] + 1 };
}

// Where an arrow callback body that starts at `start` ends: the first unmatched closer or top-level comma.
function callbackEnd(text: string, start: number): number {
  let depth = 0;
  for (let index = start; index < text.length; index++) {
    const character = text[index];
    if ('([{'.includes(character)) depth++;
    else if (')]}'.includes(character) && depth-- === 0) return index;
    else if (character === ',' && depth === 0) return index;
  }
  return text.length;
}

// Blanks out callbacks such as `other.some(item => item.active)` whose parameter shadows `alias`: their reads of
// that name are not the loop variable. Blanking instead of cutting keeps the later match offsets valid.
function withoutShadowingCallbacks(expression: string, alias: string): string {
  let result = expression;
  for (const match of expression.matchAll(arrowParameters)) {
    if (!match[1].match(bindingName)?.includes(alias)) continue;
    const end = callbackEnd(expression, match.index + match[0].length);
    result = result.slice(0, match.index) + ' '.repeat(end - match.index) + result.slice(end);
  }
  return result;
}

// A key such as `item` in `{ item: true }` names a property and reads nothing; the shorthand `{ item }` is a read.
const objectKeyBefore = /[{,]\s*$/;
const objectKeyAfter = /^\s*:/;

function isObjectKey(text: string, start: number, length: number): boolean {
  return objectKeyBefore.test(text.slice(0, start)) && objectKeyAfter.test(text.slice(start + length));
}

function readsLoopVariable(loop: Attribute, condition: Attribute): boolean {
  const target = loop.value && vueLoopTarget.exec(loop.value);
  if (!target || !condition.value) return false;
  const aliases = target[1].replaceAll(destructuringDefault, '').match(bindingName) ?? [];
  const expression = condition.value.replaceAll(quotedText, "''");
  return aliases.some((alias) => {
    const escaped = alias.replaceAll('$', String.raw`\$`);
    const visible = withoutShadowingCallbacks(expression, alias);
    const reads = new RegExp(String.raw`(?<![.\w$])${escaped}(?![\w$])`, 'g');
    return Array.from(visible.matchAll(reads)).some((match) => !isObjectKey(visible, match.index, alias.length));
  });
}

// `<li v-for="order in orders" v-if="order.paid">`: a per-item filter on the loop element itself.
function* vueFilteredLoops(
  elements: readonly MarkupElement[],
  readAttributes: ReadAttributes,
  starts: number[],
): Generator<{ line: number; column: number }> {
  for (const element of elements) {
    if (element.vuePre) continue;
    const attributes = readAttributes(element);
    const loops = attributes.filter(({ name }) => name === 'v-for');
    const condition = attributes.find(({ name }) => name === 'v-if');
    if (loops.length === 1 && condition && readsLoopVariable(loops[0], condition))
      yield attributePosition(element, condition, starts);
    yield* vueFilteredLoops(element.children, readAttributes, starts);
  }
}

const vueRule = 'vue-v-for-missing-key';
const vueFilterRule = 'vue-v-if-with-v-for';

function scanVueTracking(file: string, text: string): { findings: Finding[]; document?: MarkupDocument } {
  const numeric = readVueNumericConstants(file, text);
  const scopes = new WeakMap<MarkupElement, readonly ReadonlySet<string>[]>();
  const document = readVueTemplate(
    file,
    text,
    numeric.size ? { vueLoopScope: (element, names) => scopes.set(element, names) } : undefined,
  );
  if (!document) return { findings: [] };
  const starts = lineStarts(text);
  const readAttributes = attributeReader(document, starts);
  const findings: Finding[] = Array.from(vueLoops(document.roots, readAttributes, starts), ({ line, column }) => ({
    file,
    line,
    column,
    ruleId: vueRule,
    message:
      'This `v-for` has no `key`. Use a stable unique item identifier so Vue can reuse the matching nodes when the list changes.',
  }));
  for (const { line, column } of vueFilteredLoops(document.roots, readAttributes, starts)) {
    findings.push({
      file,
      line,
      column,
      ruleId: vueFilterRule,
      message:
        'This `v-if` filters the items of the `v-for` on the same element. Vue 2 re-checks every item of the whole list on every render; Vue 3 evaluates the `v-if` before the loop, where the loop variable does not exist. Loop over a `computed` list that is already filtered, or move the `v-if` to an inner element.',
    });
  }
  const at = (element: MarkupElement, attribute: Attribute) => attributePosition(element, attribute, starts);
  findings.push(...vueIndexKeyFindings(document, readAttributes, at, numeric, scopes));
  return { findings: withReviewedReasons(text, findings), document };
}

function vueTrackingPreview(file: string, text: string, line: number, column: number) {
  const document = readVueTemplate(file, text);
  if (!document) return;
  const starts = lineStarts(text);
  for (const candidate of vueLoops(document.roots, attributeReader(document, starts), starts)) {
    if (candidate.line === line && candidate.column === column) return candidate.preview;
  }
}

function angularLocalNames(template: string): Set<string> {
  // The markup view flattens structural containers. Treat a possible declaration anywhere
  // in the template as ambiguous instead of assigning the component field's type to it.
  const declarations = /(?:\b(?:as|let)\s+|(?:^|\s)(?:#|ref-|let-)|@for\s*\(\s*)([$A-Z_a-z][$\w]*)/g;
  return new Set(Array.from(template.matchAll(declarations), (match) => match[1]));
}

function angularTrackingCandidate(template: string, expression: string) {
  // Encoded identifiers, prefixes or whitespace can hide template declarations from this scan.
  if (/&#(?:\d|x[\da-f])|&(?:Tab|NewLine|num|dollar|lowbar|UnderBar);/i.test(template)) return;
  const locals = angularLocalNames(template);
  const document = templateDocument('', template, 'angular');
  const starts = lineStarts(template);
  const matches = Array.from(walkElements(document.roots)).flatMap((element) => {
    const attributes = openingAttributes(document, element, starts);
    const loop = attributes.find(({ name }) => name === '*ngFor');
    if (!loop?.value || loop.value.trim() !== expression) return [];
    const alias = angularAlias.exec(loop.value);
    if (!alias || locals.has(alias[2])) return [];
    const bindings = element.isIntrinsic ? angularIdBindings : angularAttributeIdBindings;
    const identity = explicitIdentity(attributes, bindings, alias[1]);
    if (!identity) return [];
    return [
      {
        list: alias[2],
        property: identity.property,
        end: loop.end - 1,
        separator: /;\s*$/.test(loop.value) ? ' ' : '; ',
      },
    ];
  });
  return matches.length === 1 ? matches[0] : undefined;
}

export { angularLocalNames, angularTrackingCandidate, scanVueTracking, vueRule, vueTrackingPreview };
