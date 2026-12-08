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
import { extractComponentScript } from '../../shared/analysis/component-scripts.js';
import { lineStartsOf } from '../../shared/fix/fix-hunks.js';
import type { MarkupElement } from '../../accessibility/markup.js';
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
const svelteSpreadStart = /^\{\s*\.\.\./;
const vueObjectBinding = /^v-bind(?:\.[\w-]+)*$/;
const vueDynamicBinding = /^(?::|v-bind:)\[/;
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
const sveltePathExports = new Set(['asset', 'assets', 'base', 'resolve', 'resolveRoute']);
const vueRouteDeclaration = /\b(?:const|let|var)\s+([$A-Z_a-z][$\w]*)\s*=\s*useRoute\s*\(\s*\)/g;

type Source = 'safe' | 'query' | 'unknown';

interface RawAttribute {
  name: string;
  value: string | undefined;
  offset: number;
}

interface ComponentEvidence {
  isSvelte: boolean;
  routeNames: ReadonlySet<string>;
  pathHelpers: ReadonlySet<string>;
  svelteAssetNames: ReadonlySet<string>;
  sveltePageNames: ReadonlySet<string>;
  svelteBaseNames: ReadonlySet<string>;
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

function bindingNameContains(binding: ts.BindingName, target: string): boolean {
  if (ts.isIdentifier(binding)) return binding.text === target;
  if (ts.isObjectBindingPattern(binding)) {
    return binding.elements.some((element) => bindingNameContains(element.name, target));
  }
  return binding.elements.some(
    (element) => !ts.isOmittedExpression(element) && bindingNameContains(element.name, target),
  );
}

function isShadowedInExpression(identifier: ts.Identifier): boolean {
  const target = identifier.text;
  for (let current: ts.Node | undefined = identifier.parent; current; current = current.parent) {
    if (ts.isFunctionLike(current)) {
      if (current.parameters.some((parameter) => bindingNameContains(parameter.name, target))) return true;
      if ((ts.isFunctionExpression(current) || ts.isFunctionDeclaration(current)) && current.name?.text === target) {
        return true;
      }
    } else if (ts.isBlock(current)) {
      for (const statement of current.statements) {
        if (ts.isVariableStatement(statement)) {
          if (statement.declarationList.declarations.some((decl) => bindingNameContains(decl.name, target)))
            return true;
        } else if (ts.isFunctionDeclaration(statement) && statement.name?.text === target) {
          return true;
        }
      }
    } else if (ts.isCatchClause(current) && current.variableDeclaration) {
      if (bindingNameContains(current.variableDeclaration.name, target)) return true;
    }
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

// A configured base starts with a slash, but the default base can be empty.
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
  return 'safe';
}

function concatenationSource(
  node: ts.BinaryExpression,
  evidence: ComponentEvidence,
  shadowed?: ReadonlySet<string>,
): Source {
  const parts: ts.Expression[] = [];
  const collect = (expr: ts.Expression): void => {
    const inner = ts.skipOuterExpressions(expr);
    if (ts.isBinaryExpression(inner) && inner.operatorToken.kind === ts.SyntaxKind.PlusToken) {
      collect(inner.left);
      collect(inner.right);
    } else {
      parts.push(inner);
    }
  };
  collect(node);
  let prefixes = [''];
  for (const part of parts) {
    if (!prefixes.length) return 'safe';
    const literals = literalAlternatives(part, evidence, shadowed);
    if (!literals) return sourceAfterPrefixes(prefixes, part, evidence, shadowed);
    prefixes = openPrefixes(prefixes, literals);
  }
  return 'safe';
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
  return 'safe';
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
  const bound = vueBindingPattern.exec(attribute.name)?.[1];
  return bound && attribute.value !== undefined ? { name: bound.toLowerCase(), value: attribute.value } : undefined;
}

function literalSpreadProperties(expression: ts.Expression): ReadonlyMap<string, ts.Expression> | undefined {
  const object = ts.skipOuterExpressions(expression);
  if (!ts.isObjectLiteralExpression(object)) return;
  const properties = new Map<string, ts.Expression>();
  const rawKeyByNormalized = new Map<string, string>();
  for (const property of object.properties) {
    if (ts.isMethodDeclaration(property)) {
      const key = property.name;
      if (!ts.isIdentifier(key) && !ts.isStringLiteralLike(key)) return;
      if (urlAttributeTags.has(key.text.toLowerCase())) return;
      continue;
    }
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
    const key = property.name;
    if (!ts.isIdentifier(key) && !ts.isStringLiteralLike(key)) return;
    const normalized = key.text.toLowerCase();
    if (!urlAttributeTags.has(normalized)) continue;
    // Different spellings of the same attribute can have framework-specific precedence.
    const previousRawKey = rawKeyByNormalized.get(normalized);
    if (previousRawKey !== undefined && previousRawKey !== key.text) return;
    rawKeyByNormalized.set(normalized, key.text);
    properties.set(normalized, ts.isPropertyAssignment(property) ? property.initializer : key);
  }
  return properties;
}

function literalSpread(attributes: readonly RawAttribute[], isSvelte: boolean) {
  const spreads = attributes.filter(({ name }) =>
    isSvelte ? svelteSpreadStart.test(name) : vueObjectBinding.test(name),
  );
  if (spreads.length !== 1) return;
  const [attribute] = spreads;
  if (!isSvelte && attribute.name !== 'v-bind') return;
  const text = isSvelte
    ? attribute.name.replace(svelteSpreadStart, '').slice(0, -1)
    : attribute.value && decodeVueExpression(unquoted(attribute.value));
  const expression = text && parseExpression(text);
  const properties = expression && literalSpreadProperties(expression);
  return properties ? { attribute, properties } : undefined;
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
    return attribute.name.toLowerCase() === name || urlBinding(attribute, isSvelte)?.name === name;
  });
}

function spreadUrlFindings(
  attributes: readonly RawAttribute[],
  tagName: string,
  evidence: ComponentEvidence,
  starts: readonly number[],
  shadowed?: ReadonlySet<string>,
): FileFinding[] {
  const spread = literalSpread(attributes, evidence.isSvelte);
  if (!spread) return [];
  const findings: FileFinding[] = [];
  for (const [name, expression] of spread.properties) {
    if (!urlAttributeTags.get(name)?.has(tagName)) continue;
    if (spreadCanBeOverridden(attributes, spread.attribute, name, evidence.isSvelte)) continue;
    const source = leadingSource(expression, evidence, shadowed);
    if (source !== 'safe') findings.push(finding(starts, spread.attribute, name, source));
  }
  return findings;
}

function* svelteNamedImports(file: string, text: string) {
  if (!text.includes('$app/')) return;
  let script;
  try {
    script = extractComponentScript(file, text);
  } catch {
    // Template URL findings can still be contextual when a component's script cannot be located.
    return;
  }
  if (!script) return;
  const source = ts.createSourceFile(file + script.extension, script.text, ts.ScriptTarget.Latest);
  for (const statement of source.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) continue;
    const { importClause, moduleSpecifier } = statement;
    const bindings = importClause?.namedBindings;
    if (importClause?.isTypeOnly || !bindings || !ts.isNamedImports(bindings)) continue;
    for (const binding of bindings.elements) {
      if (!binding.isTypeOnly) {
        yield {
          module: moduleSpecifier.text,
          exported: (binding.propertyName ?? binding.name).text,
          local: binding.name.text,
        };
      }
    }
  }
}

function componentEvidence(file: string, text: string): ComponentEvidence {
  const isSvelte = file.toLowerCase().endsWith('.svelte');
  const pathHelpers = new Set<string>();
  const svelteAssetNames = new Set<string>();
  const sveltePageNames = new Set<string>();
  const svelteBaseNames = new Set<string>();
  if (isSvelte) {
    for (const imported of svelteNamedImports(file, text)) {
      const { module, exported, local } = imported;
      if (module === '$app/paths' && sveltePathExports.has(exported)) pathHelpers.add(local);
      if (module === '$app/paths' && exported === 'asset') svelteAssetNames.add(local);
      if (module === '$app/paths' && exported === 'base') svelteBaseNames.add(local);
      if (exported === 'page' && module === '$app/state') sveltePageNames.add(local);
      if (exported === 'page' && module === '$app/stores') sveltePageNames.add(`$${local}`);
    }
  }
  return {
    isSvelte,
    routeNames: isSvelte ? new Set() : new Set(Array.from(text.matchAll(vueRouteDeclaration), (match) => match[1])),
    pathHelpers,
    svelteAssetNames,
    sveltePageNames,
    svelteBaseNames,
  };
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

function readDocument(file: string, text: string, noteSkip?: (reason: string) => void) {
  try {
    return file.toLowerCase().endsWith('.vue') ? readVueTemplate(file, text, true) : markupDocument(file, text);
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
  const document = readDocument(file, text, noteSkip);
  if (!document) return [];
  const evidence = componentEvidence(file, text);
  const starts = lineStartsOf(text);
  const findings: FileFinding[] = [];
  try {
    for (const element of urlElements(document.roots)) {
      const attributes = openingAttributes(text, starts[element.line - 1] + element.column - 1);
      if (attributes === 'unclosed-brace') {
        if (evidence.isSvelte) noteSkip?.('Unclosed Svelte attribute expression prevents URL binding analysis.');
        continue;
      }
      for (const attribute of attributes) {
        const binding = urlBinding(attribute, evidence.isSvelte);
        if (!binding || !urlAttributeTags.get(binding.name)?.has(element.tagName)) continue;
        const source = evidence.isSvelte
          ? svelteSource(binding.value, evidence, element.scopedNames)
          : vueSource(binding.value, evidence, element.scopedNames);
        if (source === 'unreadable') {
          noteSkip?.('Svelte URL binding contains an unreadable expression.');
          continue;
        }
        if (source && source !== 'safe') findings.push(finding(starts, attribute, binding.name, source));
      }
      findings.push(...spreadUrlFindings(attributes, element.tagName, evidence, starts, element.scopedNames));
    }
  } catch (error) {
    if (error instanceof TemplateBraceBudgetError) {
      noteSkip?.(error.message);
      return [];
    }
    throw error;
  }
  return findings;
}

export { checkTemplateUrlBindings, ruleId as templateJavaScriptUrlRule };
