// template-javascript-url: a bound value at the start of a Vue or Svelte link, form action or frame
// source decides its scheme, so a `javascript:` URL runs script. Neither framework rewrites these
// URLs. The markup parser finds the elements; their opening tags are re-read here for the raw values.
import ts from 'typescript';
import { svelteBraceEnd } from '../../accessibility/template-braces.js';
import { markupDocument, readVueTemplate } from '../../accessibility/template-file.js';
import {
  decodeSvelteAttributePrefix,
  decodeVueExpression,
  unknownVueBinding,
} from '../../accessibility/template-binding-scope.js';
import { TemplateBraceBudgetError, TemplateNestingLimitError } from '../../accessibility/template-elements.js';
import { findLineIndex } from '../../performance/sql/locations.js';
import { componentEvidence, svelteScriptObserver } from './template-url-evidence.js';
import type { ComponentEvidence, SvelteScriptBlock } from './template-url-evidence.js';
import { lineStartsOf } from '../../shared/fix/fix-hunks.js';
import type { MarkupElement, TemplateObservers } from '../../accessibility/markup.js';
import type { FileFinding } from '../types/file-finding.js';

const ruleId = 'template-javascript-url';
// The elements on which each attribute loads or navigates to its URL, as in jsx-javascript-url.
const urlAttributeTags = new Map([
  ['href', new Set(['a', 'area'])],
  ['xlink:href', new Set(['a'])],
  ['action', new Set(['form'])],
  ['formaction', new Set(['button', 'input'])],
  ['src', new Set(['iframe', 'frame', 'embed'])],
]);
const vueBindingPattern = /^(?::|v-bind:)([\w:-]+?)(?:\.[\w-]+)*$/i;
const vuePropBindingPattern = /^\.([\w:-]+?)(?:\.[\w-]+)*$/i;
const svelteSpreadStart = /^\{\s*\.\.\./;
const vueObjectBinding = /^v-bind(?:\.[\w-]+)*$/;
const vueDynamicBinding = /^(?::|\.|v-bind:)\[/;
// The parser errors that mean "this template cannot be read", not a bug: stay silent on them.
const unreadableTemplateErrors = new Set(['UnsupportedVuePreprocessorError', 'UnterminatedVueComponentError']);
// URL starts that run script: `javascript:`, legacy `vbscript:`, and an HTML document as a data URL
// (a frame runs its scripts). Other data URLs, such as `data:text/csv,` downloads, do not.
const scriptUrlStarts = ['javascript:', 'vbscript:', 'data:text/html'];
// URL parsing drops leading control characters and spaces, and tabs and newlines anywhere.
const urlStrippedCodePointLimit = 0x20;
// These keep the start of their input, so the input still decides the scheme.
const prefixKeepingCalls = new Set(['String', 'decodeURI', 'decodeURIComponent', 'trim', 'toLowerCase']);
// A call by one of these names is a URL check or a path builder (nuxt-i18n `localePath`).
const safeCallPattern = /^saniti[sz]e|^(?:localePath|localeRoute|switchLocalePath)$/i;
// Translation lookups (vue-i18n `$t`, n8n `baseText`) return app text for a literal key; a missing
// key comes back as written, so the key decides the start.
const translationCalls = new Set(['$t', 't', 'baseText']);
const constantNamePattern = /^[A-Z][A-Z\d]*(?:_[A-Z\d]+)+$/;

type Source = 'safe' | 'query' | 'unknown';

interface RawAttribute {
  name: string;
  value: string | undefined;
  offset: number;
}

// Where a sticky pattern's match at `index` ends, or -1 when it does not match there.
function stickyMatchEnd(pattern: RegExp, text: string, index: number): number {
  pattern.lastIndex = index;
  return pattern.exec(text) ? pattern.lastIndex : -1;
}

// Where an attribute value starting at `start` ends: a quoted value, a Svelte `{...}` expression or
// unquoted text. -1 when a quote or brace is never closed.
function attributeValueEnd(text: string, start: number): number {
  const opener = text[start];
  if (opener === '{') {
    const close = svelteBraceEnd(text, start);
    return close === -1 ? -1 : close + 1;
  }
  if (opener === '"' || opener === "'") {
    const close = text.indexOf(opener, start + 1);
    return close === -1 ? -1 : close + 1;
  }
  return stickyMatchEnd(/[^\s>]*/y, text, start);
}

// The attributes of the opening tag at `start`, with Svelte `{...}` values kept whole.
function openingAttributes(text: string, start: number): RawAttribute[] | 'unclosed-brace' {
  const attributes: RawAttribute[] = [];
  let index = stickyMatchEnd(/<[\w:.-]+/y, text, start);
  while (index !== -1) {
    if (stickyMatchEnd(/\s*\/?>/y, text, index) !== -1) return attributes;
    const nameEnd = stickyMatchEnd(/\s*(?:[^\s"'<>/={]+|\{)/y, text, index);
    if (nameEnd === -1) return [];
    const offset = text.slice(index, nameEnd).search(/\S/) + index;
    if (text[offset] === '{') {
      const close = svelteBraceEnd(text, offset);
      if (close === -1) return 'unclosed-brace';
      attributes.push({ name: text.slice(offset, close + 1), value: undefined, offset });
      index = close + 1;
      continue;
    }
    const name = text.slice(offset, nameEnd);
    const valueStart = stickyMatchEnd(/\s*=\s*/y, text, nameEnd);
    const valueEnd = valueStart === -1 ? -1 : attributeValueEnd(text, valueStart);
    if (valueStart !== -1 && valueEnd === -1) return text[valueStart] === '{' ? 'unclosed-brace' : [];
    const value = valueStart === -1 ? undefined : text.slice(valueStart, valueEnd);
    attributes.push({ name, value, offset });
    index = valueStart === -1 ? nameEnd : valueEnd;
  }
  return [];
}

function unquoted(value: string): string {
  return /^(["']).*\1$/s.test(value) ? value.slice(1, -1) : value;
}

// Whether a constant start leaves the URL open to what follows: `'java'` can still become
// `javascript:`, and after `javascript:` or `data:text/html` the rest is script. `/`, `#`, `?` or `https://` settle it.
function openSchemePrefix(prefix: string): string | undefined {
  let first = 0;
  while (first < prefix.length && prefix.charCodeAt(first) <= urlStrippedCodePointLimit) first++;
  const start = prefix
    .slice(first)
    .replaceAll(/[\t\n\r]/g, '')
    .toLowerCase();
  const complete = scriptUrlStarts.find((scriptStart) => start.startsWith(scriptStart));
  if (complete) return complete;
  if (scriptUrlStarts.some((scriptStart) => scriptStart.startsWith(start))) return start;
}

function parseExpression(expression: string): ts.Expression | undefined {
  const parsed = ts.createSourceFile('binding.ts', `(${expression});`, ts.ScriptTarget.Latest, true);
  const [statement] = parsed.statements;
  if (parsed.parseDiagnostics?.length || parsed.statements.length !== 1) return undefined;
  return ts.isExpressionStatement(statement) ? statement.expression : undefined;
}

function rootAndPath(node: ts.Expression): { root: ts.Identifier; path: string[] } | undefined {
  const path: string[] = [];
  let current = ts.skipOuterExpressions(node);
  while (ts.isPropertyAccessExpression(current) || ts.isCallExpression(current)) {
    if (ts.isCallExpression(current)) {
      current = ts.skipOuterExpressions(current.expression);
      continue;
    }
    path.unshift(current.name.text);
    current = ts.skipOuterExpressions(current.expression);
  }
  return ts.isIdentifier(current) ? { root: current, path } : undefined;
}

function bindingDeclaresIdentifier(binding: ts.BindingName, target: string): boolean {
  if (ts.isIdentifier(binding)) return binding.text === target;
  if (ts.isObjectBindingPattern(binding)) {
    return binding.elements.some((element) => bindingDeclaresIdentifier(element.name, target));
  }
  return binding.elements.some(
    (element) => !ts.isOmittedExpression(element) && bindingDeclaresIdentifier(element.name, target),
  );
}

function statementDeclaresIdentifier(statement: ts.Statement, target: string): boolean {
  if (ts.isVariableStatement(statement)) {
    return statement.declarationList.declarations.some((decl) => bindingDeclaresIdentifier(decl.name, target));
  }
  return (ts.isFunctionDeclaration(statement) || ts.isClassDeclaration(statement)) && statement.name?.text === target;
}

function scopeDeclaresIdentifier(node: ts.Node, target: string): boolean {
  if (ts.isFunctionLike(node)) {
    if (node.parameters.some((parameter) => bindingDeclaresIdentifier(parameter.name, target))) return true;
    return (ts.isFunctionExpression(node) || ts.isFunctionDeclaration(node)) && node.name?.text === target;
  }
  if (ts.isBlock(node)) {
    return node.statements.some((statement) => statementDeclaresIdentifier(statement, target));
  }
  if (ts.isForStatement(node) || ts.isForOfStatement(node) || ts.isForInStatement(node)) {
    return Boolean(
      node.initializer &&
      ts.isVariableDeclarationList(node.initializer) &&
      node.initializer.declarations.some((decl) => bindingDeclaresIdentifier(decl.name, target)),
    );
  }
  return Boolean(
    ts.isCatchClause(node) &&
    node.variableDeclaration &&
    bindingDeclaresIdentifier(node.variableDeclaration.name, target),
  );
}

function isShadowedInExpression(identifier: ts.Identifier): boolean {
  const target = identifier.text;
  for (let current: ts.Node | undefined = identifier.parent; current; current = current.parent) {
    if (scopeDeclaresIdentifier(current, target)) return true;
  }
  return false;
}

function isShadowed(identifier: ts.Identifier, shadowed?: ReadonlySet<string>): boolean {
  return (
    Boolean(shadowed && (shadowed.has(identifier.text) || shadowed.has(unknownVueBinding))) ||
    isShadowedInExpression(identifier)
  );
}

// `$route.query.next`, `route.query.next` after `const route = useRoute()`, and SvelteKit
// `$page.url.searchParams.get('next')` / `page.url.searchParams.get('next')`.
function readsQuery(node: ts.Expression, evidence: ComponentEvidence, shadowed?: ReadonlySet<string>): boolean {
  const chain = rootAndPath(node);
  if (!chain || isShadowed(chain.root, shadowed)) return false;
  if (evidence.isSvelte) {
    return (
      evidence.sveltePageNames.has(chain.root.text) && /^url\.searchParams\.get(?:All)?$/.test(chain.path.join('.'))
    );
  }
  const isRoute = chain.root.text === '$route' || evidence.routeNames.has(chain.root.text);
  return isRoute && chain.path[0] === 'query';
}

function calleeName(call: ts.CallExpression): string | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee)) return callee.text;
  return ts.isPropertyAccessExpression(callee) ? callee.name.text : undefined;
}

function combine(sources: Source[]): Source {
  if (sources.includes('query')) return 'query';
  return sources.every((source) => source === 'safe') ? 'safe' : 'unknown';
}

function literalAlternatives(
  expression: ts.Expression,
  evidence: ComponentEvidence,
  shadowed?: ReadonlySet<string>,
): string[] | undefined {
  const alternatives: string[] = [];
  const pending = [expression];
  for (let next = pending.pop(); next; next = pending.pop()) {
    const value = ts.skipOuterExpressions(next);
    const piece = literalPrefixPiece(value, evidence, shadowed);
    if (piece !== undefined) alternatives.push(piece);
    else if (ts.isConditionalExpression(value)) pending.push(value.whenTrue, value.whenFalse);
    else return;
  }
  return alternatives;
}

function openPrefixes(prefixes: readonly string[], literals: readonly string[]): string[] {
  const open = new Set<string>();
  // Keep only canonical prefixes of the recognized schemes. This bounds the number of live branches.
  for (const literal of literals) {
    for (const prefix of prefixes) {
      const next = openSchemePrefix(prefix + literal);
      if (next !== undefined) open.add(next);
    }
  }
  return [...open];
}

function sourceAfterPrefixes(
  prefixes: readonly string[],
  value: ts.Expression,
  evidence: ComponentEvidence,
  shadowed?: ReadonlySet<string>,
): Source {
  const source = leadingSource(value, evidence, shadowed);
  return prefixes.some(Boolean) ? combine(['unknown', source]) : source;
}

// An empty SvelteKit base leaves the written text to decide the scheme, so a complete script scheme at the end of a
// constant expression is still a script URL.
function settledSource(prefixes: readonly string[]): Source {
  return prefixes.some((prefix) => scriptUrlStarts.includes(prefix)) ? 'unknown' : 'safe';
}

// A configured base or assets prefix starts with a slash, but the default can be empty.
function literalPrefixPiece(
  value: ts.Expression,
  evidence: ComponentEvidence,
  shadowed?: ReadonlySet<string>,
): string | undefined {
  if (ts.isStringLiteralLike(value)) return value.text;
  if (ts.isIdentifier(value) && evidence.svelteBaseNames.has(value.text) && !isShadowed(value, shadowed)) return '';
  return undefined;
}

function templateSource(
  node: ts.TemplateExpression,
  evidence: ComponentEvidence,
  shadowed?: ReadonlySet<string>,
): Source {
  let prefixes = openPrefixes([''], [node.head.text]);
  for (const span of node.templateSpans) {
    if (!prefixes.length) return 'safe';
    const literals = literalAlternatives(span.expression, evidence, shadowed);
    if (!literals) return sourceAfterPrefixes(prefixes, span.expression, evidence, shadowed);
    prefixes = openPrefixes(openPrefixes(prefixes, literals), [span.literal.text]);
  }
  return settledSource(prefixes);
}

function concatenationSource(
  node: ts.BinaryExpression,
  evidence: ComponentEvidence,
  shadowed?: ReadonlySet<string>,
): Source {
  const pending: ts.Expression[] = [node];
  let prefixes = [''];
  for (let next = pending.pop(); next; next = pending.pop()) {
    const inner = ts.skipOuterExpressions(next);
    if (ts.isBinaryExpression(inner) && inner.operatorToken.kind === ts.SyntaxKind.PlusToken) {
      pending.push(inner.right, inner.left);
      continue;
    }
    const literals = literalAlternatives(inner, evidence, shadowed);
    if (!literals) return sourceAfterPrefixes(prefixes, inner, evidence, shadowed);
    prefixes = openPrefixes(prefixes, literals);
    if (!prefixes.length) return 'safe';
  }
  return settledSource(prefixes);
}

// What decides the start of the bound value: a constant start, a route query read, or something unknown.
function leadingSource(node: ts.Expression, evidence: ComponentEvidence, shadowed?: ReadonlySet<string>): Source {
  const value = ts.skipOuterExpressions(node);
  if (ts.isStringLiteralLike(value)) return 'safe';
  if (ts.isTemplateExpression(value)) return templateSource(value, evidence, shadowed);
  if (ts.isConditionalExpression(value)) {
    return combine([
      leadingSource(value.whenTrue, evidence, shadowed),
      leadingSource(value.whenFalse, evidence, shadowed),
    ]);
  }
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    return concatenationSource(value, evidence, shadowed);
  }
  if (ts.isBinaryExpression(value)) return combine([leadingSource(value.left, evidence, shadowed), 'unknown']);
  if (readsQuery(value, evidence, shadowed)) return 'query';
  if (ts.isCallExpression(value)) return callSource(value, evidence, shadowed);
  if (
    ts.isIdentifier(value) &&
    evidence.pathHelpers.has(value.text) &&
    !evidence.svelteAssetNames.has(value.text) &&
    !isShadowed(value, shadowed)
  ) {
    return 'safe';
  }
  return isConstantOrRouterLink(value) ? 'safe' : 'unknown';
}

// `DOCS_URL` or `links.PRICING_URL` names a module constant, and `router.resolve(to).href` an in-app route.
function isConstantOrRouterLink(value: ts.Expression): boolean {
  const name = ts.isIdentifier(value) ? value.text : ts.isPropertyAccessExpression(value) ? value.name.text : '';
  if (constantNamePattern.test(name)) return true;
  if (!ts.isPropertyAccessExpression(value) || name !== 'href') return false;
  const receiver = ts.skipOuterExpressions(value.expression);
  return ts.isCallExpression(receiver) && calleeName(receiver) === 'resolve';
}

function callSource(call: ts.CallExpression, evidence: ComponentEvidence, shadowed?: ReadonlySet<string>): Source {
  const name = calleeName(call);
  if (name === undefined) return 'unknown';
  if (safeCallPattern.test(name)) return 'safe';
  const callee = ts.skipOuterExpressions(call.expression);
  const [firstArgument] = call.arguments;
  if (ts.isIdentifier(callee) && evidence.pathHelpers.has(callee.text) && !isShadowed(callee, shadowed)) {
    if (evidence.svelteAssetNames.has(callee.text)) {
      return firstArgument ? leadingSource(firstArgument, evidence, shadowed) : 'unknown';
    }
    return 'safe';
  }
  if (translationCalls.has(name)) return firstArgument ? leadingSource(firstArgument, evidence, shadowed) : 'unknown';
  const receiver = ts.isPropertyAccessExpression(call.expression) ? call.expression.expression : firstArgument;
  return prefixKeepingCalls.has(name) && receiver ? leadingSource(receiver, evidence, shadowed) : 'unknown';
}

// Svelte decodes literal text chunks independently from their interpolations.
function svelteSource(
  value: string,
  evidence: ComponentEvidence,
  shadowed?: ReadonlySet<string>,
): Source | 'unreadable' | undefined {
  const text = unquoted(value);
  if (!text.includes('{')) return undefined;
  let prefixes = [''];
  let start = 0;
  for (let open = text.indexOf('{'); open !== -1; open = text.indexOf('{', start)) {
    prefixes = openPrefixes(prefixes, [decodeSvelteAttributePrefix(text.slice(start, open))]);
    if (!prefixes.length) return 'safe';
    const close = svelteBraceEnd(text, open);
    const expression = close === -1 ? undefined : parseExpression(text.slice(open + 1, close));
    if (!expression) return 'unreadable';
    const literals = literalAlternatives(expression, evidence, shadowed);
    if (!literals) return sourceAfterPrefixes(prefixes, expression, evidence, shadowed);
    prefixes = openPrefixes(prefixes, literals);
    start = close + 1;
  }
  if (start < text.length) {
    prefixes = openPrefixes(prefixes, [decodeSvelteAttributePrefix(text.slice(start))]);
  }
  return prefixes.some((prefix) => scriptUrlStarts.includes(prefix)) ? 'unknown' : 'safe';
}

function vueSource(value: string, evidence: ComponentEvidence, shadowed?: ReadonlySet<string>): Source | undefined {
  const source = decodeVueExpression(unquoted(value));
  const expression = source === undefined ? undefined : parseExpression(source);
  return expression && leadingSource(expression, evidence, shadowed);
}

function urlBinding(attribute: RawAttribute, isSvelte: boolean): { name: string; value: string } | undefined {
  if (isSvelte) {
    const shorthand = /^\{\s*([\w:-]+)\s*\}$/.exec(attribute.name)?.[1];
    if (shorthand) return { name: shorthand.toLowerCase(), value: `{${shorthand}}` };
    return attribute.value === undefined ? undefined : { name: attribute.name.toLowerCase(), value: attribute.value };
  }
  // `.href` is the Vue shorthand for `v-bind:href.prop`, so it sets the DOM property that navigates all the same.
  const bound = (vueBindingPattern.exec(attribute.name) ?? vuePropBindingPattern.exec(attribute.name))?.[1];
  return bound && attribute.value !== undefined ? { name: bound.toLowerCase(), value: attribute.value } : undefined;
}

// One own property of a literal attribute spread as the spread reads it: a data property carries its value, a method
// copies as a function, and an accessor calls the getter its last definition keeps.
interface LiteralDefinition {
  kind: 'data' | 'method' | 'accessor';
  value?: ts.Expression;
  getter: boolean;
  rawKey: string;
  firstIndex: number;
}

function literalKeyName(name: ts.PropertyName): string | undefined {
  if (ts.isIdentifier(name) || ts.isStringLiteralLike(name)) return name.text;
  // A numeric key names the same own property as its decimal string, so `{ 0: value }` is readable.
  return ts.isNumericLiteral(name) ? name.text : undefined;
}

function isArrayIndexKey(key: string): boolean {
  return (key === '0' || /^[1-9]\d*$/.test(key)) && Number(key) < 0xffffffff;
}

// What a literal spread supplies: the URL values it copies and every URL key it defines, whichever value kind supplies it.
interface LiteralSpreadProperties {
  readonly properties: ReadonlyMap<string, ts.Expression | undefined>;
  readonly definedKeys: ReadonlySet<string>;
}

function literalSpreadProperties(expression: ts.Expression): LiteralSpreadProperties | undefined {
  const object = ts.skipOuterExpressions(expression);
  if (!ts.isObjectLiteralExpression(object)) return;
  const definitions = new Map<string, LiteralDefinition>();
  for (const property of object.properties) {
    let kind: LiteralDefinition['kind'];
    let value: ts.Expression | undefined;
    if (ts.isMethodDeclaration(property)) kind = 'method';
    else if (ts.isGetAccessorDeclaration(property) || ts.isSetAccessorDeclaration(property)) kind = 'accessor';
    else if (ts.isPropertyAssignment(property)) {
      kind = 'data';
      value = property.initializer;
    } else if (ts.isShorthandPropertyAssignment(property)) {
      kind = 'data';
      value = property.name;
    } else return;
    const key = literalKeyName(property.name);
    if (key === undefined) return;
    const previous = definitions.get(key);
    // A key keeps the position of its first definition, which orders the own keys the spread reads. The last
    // definition supplies the value: a data property or method replaces an accessor, while a getter and setter pair
    // stays one accessor property, and a later getter or setter replaces only its own half.
    const replacedGetter = previous?.kind === 'accessor' && previous.getter === true;
    definitions.set(key, {
      kind,
      value,
      getter: kind === 'accessor' && (ts.isGetAccessorDeclaration(property) || replacedGetter),
      rawKey: key,
      firstIndex: previous?.firstIndex ?? definitions.size,
    });
  }
  // A spread calls a surviving getter as it reads the key, so a getter that runs before a URL property can replace
  // its value before the spread copies it. Array-index keys are read first, in ascending order, then the string keys.
  const getters = [...definitions].filter(([, definition]) => definition.kind === 'accessor' && definition.getter);
  const indexGetterRead = getters.some(([key]) => isArrayIndexKey(key));
  const stringGetterIndexes = getters
    .filter(([key]) => !isArrayIndexKey(key))
    .map(([, definition]) => definition.firstIndex);
  const properties = new Map<string, ts.Expression | undefined>();
  const definedKeys = new Set<string>();
  const rawKeyByNormalized = new Map<string, string>();
  for (const [key, definition] of definitions) {
    const normalized = key.toLowerCase();
    if (!urlAttributeTags.has(normalized)) continue;
    // Different spellings of the same attribute can have framework-specific precedence.
    const previousRawKey = rawKeyByNormalized.get(normalized);
    if (previousRawKey !== undefined && previousRawKey !== definition.rawKey) return;
    rawKeyByNormalized.set(normalized, definition.rawKey);
    // The spread writes every key it defines, so a later spread replaces an earlier explicit attribute even when the
    // value it copies is not a URL: a method copies as a function and a setter-only accessor reads as undefined.
    definedKeys.add(normalized);
    // A method copies as a function and a setter-only accessor reads as undefined, so neither supplies a URL.
    if (definition.kind === 'method' || (definition.kind === 'accessor' && !definition.getter)) continue;
    const getterRead =
      definition.kind === 'accessor' ||
      indexGetterRead ||
      stringGetterIndexes.some((index) => index < definition.firstIndex);
    properties.set(normalized, getterRead ? undefined : definition.value);
  }
  return { properties, definedKeys };
}

function literalSpread(attributes: readonly RawAttribute[], isSvelte: boolean) {
  const spreads = attributes.filter(({ name }) =>
    isSvelte ? svelteSpreadStart.test(name) : vueObjectBinding.test(name),
  );
  if (spreads.length !== 1) return;
  const [attribute] = spreads;
  const text = isSvelte
    ? attribute.name.replace(svelteSpreadStart, '').slice(0, -1)
    : attribute.value && decodeVueExpression(unquoted(attribute.value));
  const expression = text && parseExpression(text);
  const spreadProperties = expression && literalSpreadProperties(expression);
  return spreadProperties ? { attribute, ...spreadProperties } : undefined;
}

function spreadCanBeOverridden(
  attributes: readonly RawAttribute[],
  spread: RawAttribute,
  name: string,
  isSvelte: boolean,
): boolean {
  return attributes.some((attribute) => {
    if (attribute === spread || (isSvelte && attribute.offset < spread.offset)) return false;
    if (!isSvelte && vueDynamicBinding.test(attribute.name)) return true;
    if (
      !isSvelte &&
      attribute.value !== undefined &&
      vuePropBindingPattern.exec(attribute.name)?.[1]?.toLowerCase() === name
    ) {
      return true;
    }
    return attribute.name.toLowerCase() === name || urlBinding(attribute, isSvelte)?.name === name;
  });
}

// One element's attributes and the file evidence the URL checks read for it.
interface ElementUrlContext {
  readonly element: MarkupElement;
  readonly attributes: readonly RawAttribute[];
  readonly evidence: ComponentEvidence;
  readonly starts: readonly number[];
  readonly noteSkip?: (reason: string) => void;
}

// Svelte applies attributes in source order, so a literal spread written after an attribute replaces its value, even
// when the spread defines the key as a method or a setter-only accessor instead of a URL value.
function spreadCoversAttribute(
  spread: ReturnType<typeof literalSpread>,
  attribute: RawAttribute,
  name: string,
  isSvelte: boolean,
): boolean {
  return Boolean(isSvelte && spread && spread.attribute.offset > attribute.offset && spread.definedKeys.has(name));
}

function directUrlFindings({ element, attributes, evidence, starts, noteSkip }: ElementUrlContext): FileFinding[] {
  const spread = literalSpread(attributes, evidence.isSvelte);
  const findings: FileFinding[] = [];
  for (const attribute of attributes) {
    const binding = urlBinding(attribute, evidence.isSvelte);
    if (!binding || !urlAttributeTags.get(binding.name)?.has(element.tagName)) continue;
    if (spreadCoversAttribute(spread, attribute, binding.name, evidence.isSvelte)) continue;
    const source = evidence.isSvelte
      ? svelteSource(binding.value, evidence, element.scopedNames)
      : vueSource(binding.value, evidence, element.scopedNames);
    if (source === 'unreadable') {
      noteSkip?.('Svelte URL binding contains an unreadable expression.');
      continue;
    }
    if (source && source !== 'safe') findings.push(finding(starts, attribute, binding.name, source));
  }
  return findings;
}

function spreadUrlFindings(
  spread: NonNullable<ReturnType<typeof literalSpread>>,
  { element, attributes, evidence, starts }: ElementUrlContext,
): FileFinding[] {
  const findings: FileFinding[] = [];
  for (const [name, expression] of spread.properties) {
    if (!urlAttributeTags.get(name)?.has(element.tagName)) continue;
    if (spreadCanBeOverridden(attributes, spread.attribute, name, evidence.isSvelte)) continue;
    const source = expression ? leadingSource(expression, evidence, element.scopedNames) : 'unknown';
    if (source !== 'safe') findings.push(finding(starts, spread.attribute, name, source));
  }
  return findings;
}

// The URL bindings of one element: its written attributes plus the URL properties of a single literal spread.
function elementUrlFindings(
  element: MarkupElement,
  text: string,
  evidence: ComponentEvidence,
  starts: readonly number[],
  noteSkip?: (reason: string) => void,
): FileFinding[] {
  const attributes = openingAttributes(text, starts[element.line - 1] + element.column - 1);
  if (attributes === 'unclosed-brace') {
    if (evidence.isSvelte) noteSkip?.('Unclosed Svelte attribute expression prevents URL binding analysis.');
    return [];
  }
  const context: ElementUrlContext = { element, attributes, evidence, starts, noteSkip };
  const spread = literalSpread(attributes, evidence.isSvelte);
  return spread ? [...directUrlFindings(context), ...spreadUrlFindings(spread, context)] : directUrlFindings(context);
}

function lineAndColumn(starts: readonly number[], offset: number) {
  const lineIndex = findLineIndex(starts, offset);
  return { line: lineIndex + 1, column: offset - starts[lineIndex] + 1 };
}

function* urlElements(elements: readonly MarkupElement[]): Generator<MarkupElement> {
  for (const element of elements) {
    if (element.vuePre) continue;
    if (element.isIntrinsic) yield element;
    yield* urlElements(element.children);
  }
}

function finding(starts: readonly number[], attribute: RawAttribute, name: string, source: Source): FileFinding {
  const origin = source === 'query' ? 'The route query' : 'A bound value';
  return {
    ruleId,
    ...lineAndColumn(starts, attribute.offset),
    message: `${origin} decides the scheme of \`${name}\`, so a \`javascript:\` URL runs script when the link or form is used (XSS). Allow only http(s) or relative URLs before binding it.`,
    ...(source === 'unknown' && {
      contextualReason: 'The value source could not be traced from the template, so it may already be a safe URL.',
    }),
  };
}

function readDocument(file: string, text: string, noteSkip?: (reason: string) => void, observers?: TemplateObservers) {
  try {
    return file.toLowerCase().endsWith('.vue')
      ? readVueTemplate(file, text, true)
      : markupDocument(file, text, observers);
  } catch (error) {
    const unreadable =
      error instanceof TemplateBraceBudgetError ||
      error instanceof TemplateNestingLimitError ||
      (error instanceof Error && unreadableTemplateErrors.has(error.name));
    if (unreadable) {
      noteSkip?.(error.message);
      return undefined;
    }
    throw error;
  }
}

function checkTemplateUrlBindings(file: string, text: string, noteSkip?: (reason: string) => void): FileFinding[] {
  if (!/\b(?:href|src|action|formaction)\b/i.test(text)) return [];
  // A Svelte component that imports `$app/*` needs its script blocks for the path-helper evidence, so collect them
  // during the markup parse the URL checks already need instead of tokenizing the file a second time.
  const scriptBlocks: SvelteScriptBlock[] = [];
  const collectsScripts = file.toLowerCase().endsWith('.svelte') && text.includes('$app/');
  const document = readDocument(file, text, noteSkip, {
    script: collectsScripts ? svelteScriptObserver(scriptBlocks) : undefined,
    onBudgetExceeded(reason) {
      // Earlier links remain reviewable, but a later script could shadow an imported helper.
      scriptBlocks.length = 0;
      noteSkip?.(reason);
    },
  });
  if (!document) return [];
  const evidence = componentEvidence(file, text, collectsScripts ? scriptBlocks : undefined);
  const starts = lineStartsOf(text);
  const findings: FileFinding[] = [];
  try {
    for (const element of urlElements(document.roots)) {
      findings.push(...elementUrlFindings(element, text, evidence, starts, noteSkip));
    }
  } catch (error) {
    if (error instanceof TemplateBraceBudgetError) {
      noteSkip?.(error.message);
      return findings;
    }
    throw error;
  }
  return findings;
}

export { checkTemplateUrlBindings, ruleId as templateJavaScriptUrlRule };
