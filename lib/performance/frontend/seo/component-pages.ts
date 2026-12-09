// Shared by the Nuxt and SvelteKit route rules: where a component sits in its package, what its package depends on,
// and the markup around its script blocks, which the virtual script blanks out.
import path from 'node:path';
import * as bundled from 'typescript';
import { componentOfScript } from '../../../shared/analysis/component-scripts.js';
import { readBoundedSource } from '../../../shared/system/component-source.js';
import { ts } from '../../engine/compiler.js';
import { unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { BindingName, Block, CallExpression, Expression, Identifier, Node, SourceFile } from 'typescript';
import type { CheckerAdapter } from '../../../shared/types.js';
import { contentFetch, isLiteralValue } from './client-fetched-content.js';
import type { ClientFetch, StateWrite } from './client-fetched-content.js';
import { nearestPackageRoot, packagePath } from './next-routes.js';

// A component whose name says it writes the document head, such as `<Seo>`, `<MetaTags>`, `<seo-head>` or `<meta-tags>`.
const HEAD_COMPONENT = /<([A-Z][\w.]*|[a-z][a-z0-9]*(?:-[a-z0-9]+)+)/g;
const HEAD_WORDS = new Set(['seo', 'meta', 'head', 'title']);
const COMPONENT_WORD_BOUNDARY = /[._\-\d]+|(?<=[a-z])(?=[A-Z])|(?<=[A-Z])(?=[A-Z][a-z])/;
// Expressions in markup: Svelte `{…}` blocks, Vue `{{ … }}` interpolations and bound or directive attributes.
const SVELTE_EXPRESSION = /\{([^{}]*(?:\{[^{}]*\}[^{}]*)*)\}/g;
const SVELTE_EVENT_PREFIX = /(?:^|[\s"'/>])(?:on:[\w.|-]+|on[a-z]+)\s*=\s*$/i;
const VUE_BOUND_ATTRIBUTE = /\s(?::[\w.:-]+|v-(?!on:)[\w.:-]+|#[\w.-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')/g;
// Quoted strings inside a markup expression, which render constant text rather than reading a name.
const QUOTED_STRING = /'(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*"/g;
const DEPENDENCY_FIELDS = ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies'];

const dependenciesByRoot = new Map<string, Set<string>>();

function clearManifestDependenciesCache(): void {
  dependenciesByRoot.clear();
}

function manifestDependencies(root: string): Set<string> {
  const cached = dependenciesByRoot.get(root);
  if (cached) return cached;
  const names = new Set<string>();
  try {
    const manifest = JSON.parse(readText(path.join(root, 'package.json')) ?? '{}');
    for (const field of DEPENDENCY_FIELDS)
      if (manifest?.[field] && typeof manifest[field] === 'object')
        for (const name of Object.keys(manifest[field])) names.add(name);
  } catch {
    // An unreadable manifest declares nothing.
  }
  // Emptied after the scan's synchronous pass, so a manifest edited between scans is read again.
  if (!dependenciesByRoot.size) queueMicrotask(() => dependenciesByRoot.clear());
  dependenciesByRoot.set(root, names);
  return names;
}

/** Whether the package that holds `fileName` (or an ancestor package) depends on `name`. */
function packageDependsOn(fileName: string, name: string): boolean {
  for (
    let root = nearestPackageRoot(path.dirname(path.resolve(fileName)));
    root !== undefined;
    root = path.dirname(root) === root ? undefined : nearestPackageRoot(path.dirname(root))
  ) {
    if (manifestDependencies(root).has(name)) return true;
  }
  return false;
}

/** The package root of a file, for reading the package's config and shell files. */
function packageRootOf(fileName: string): string | undefined {
  return nearestPackageRoot(path.dirname(path.resolve(fileName)));
}

/** The component behind a virtual script and its path inside its package, when the script is one of `extension`. */
function scriptComponent(sourceFile: SourceFile, extension: string): { component: string; scoped: string } | undefined {
  const component = componentOfScript(sourceFile.fileName);
  if (!component?.toLowerCase().endsWith(extension)) return undefined;
  return { component, scoped: packagePath(component) };
}

function readTextOutcome(fileName: string): { status: 'ok'; text: string } | { status: 'missing' | 'unreadable' } {
  try {
    return { status: 'ok', text: readBoundedSource(fileName, 'Project') };
  } catch (error) {
    if (error && typeof error === 'object' && 'code' in error && error.code === 'ENOENT') return { status: 'missing' };
    return { status: 'unreadable' };
  }
}

function readText(fileName: string): string | undefined {
  const outcome = readTextOutcome(fileName);
  return outcome.status === 'ok' ? outcome.text : undefined;
}

function rawOpeningEnd(text: string, from: number): number {
  for (let cursor = from; cursor < text.length; cursor++) {
    const character = text[cursor];
    if (character === '>') return cursor;
    if (character !== "'" && character !== '"') continue;
    cursor = text.indexOf(character, cursor + 1);
    if (cursor === -1) break;
  }
  return -1;
}

function componentMarkupOutcome(
  fileName: string,
): { status: 'ok'; markup: string } | { status: 'missing' | 'unreadable' } {
  let text: string;
  try {
    text = readBoundedSource(fileName, fileName.toLowerCase().endsWith('.svelte') ? 'Svelte' : 'Vue');
  } catch (error) {
    if (error && typeof error === 'object' && 'code' in error && error.code === 'ENOENT') return { status: 'missing' };
    return { status: 'unreadable' };
  }
  const opener = /<!--|<(script|style)(?=[\s/>])/gi;
  const scriptEnd = /<\/script\s*>/gi;
  const styleEnd = /<\/style\s*>/gi;
  const commentEnd = /--!?>/g;
  const markup: string[] = [];
  let cursor = 0;
  for (let start = opener.exec(text); start; start = opener.exec(text)) {
    markup.push(text.slice(cursor, start.index), ' ');
    if (start[1]) {
      const openingEnd = rawOpeningEnd(text, opener.lastIndex);
      if (openingEnd === -1) return { status: 'ok', markup: markup.join('') };
      opener.lastIndex = openingEnd + 1;
      if (text[openingEnd - 1] === '/') {
        cursor = opener.lastIndex;
        continue;
      }
    }
    const closingTag = start[1]?.toLowerCase() === 'script' ? scriptEnd : start[1] ? styleEnd : commentEnd;
    closingTag.lastIndex = opener.lastIndex;
    if (!closingTag.exec(text)) return { status: 'ok', markup: markup.join('') };
    cursor = opener.lastIndex = closingTag.lastIndex;
  }
  markup.push(text.slice(cursor));
  return { status: 'ok', markup: markup.join('') };
}

/** A component's markup with its scripts, styles and comments removed, or undefined when it cannot be read. */
function componentMarkup(fileName: string): string | undefined {
  const outcome = componentMarkupOutcome(fileName);
  return outcome.status === 'ok' ? outcome.markup : undefined;
}

function rendersHeadComponent(markup: string): boolean {
  for (const [, name] of markup.matchAll(HEAD_COMPONENT)) {
    const words =
      name.toLowerCase().replaceAll('-', '') === 'metatags' ? ['meta'] : name.split(COMPONENT_WORD_BOUNDARY);
    const lastWord = words.at(-1)?.toLowerCase();
    if (lastWord && HEAD_WORDS.has(lastWord)) return true;
  }
  return false;
}

function vueInterpolations(markup: string): string[] {
  const expressions: string[] = [];
  for (let start = markup.indexOf('{{'); start !== -1; start = markup.indexOf('{{', start + 2)) {
    const end = markup.indexOf('}}', start + 2);
    if (end === -1) break;
    expressions.push(markup.slice(start + 2, end));
    start = end;
  }
  return expressions;
}

function markupExpressions(markup: string, dialect: 'svelte' | 'vue'): string[] {
  if (dialect === 'svelte')
    return [...markup.matchAll(SVELTE_EXPRESSION)]
      .filter((match) => !SVELTE_EVENT_PREFIX.test(markup.slice(0, match.index)))
      .map(([, expression]) => expression);
  return [
    ...vueInterpolations(markup),
    ...[...markup.matchAll(VUE_BOUND_ATTRIBUTE)].map(([, double, single]) => double ?? single),
  ];
}

function closingTagEnd(markup: string, tag: string, from: number): number {
  const tagToken = new RegExp(`<(\\/?)${tag}\\b[^>]*>`, 'gi');
  tagToken.lastIndex = from;
  let depth = 1;
  for (let token = tagToken.exec(markup); token; token = tagToken.exec(markup)) {
    if (token[1]) depth--;
    else if (!token[0].endsWith('/>')) depth++;
    if (depth === 0) return token.index + token[0].length;
  }
  return from;
}

function collectBindingInfo(name: BindingName, source: SourceFile, names: Set<string>, reads: string[]): void {
  if (bundled.isIdentifier(name)) {
    names.add(name.text);
    return;
  }
  if (bundled.isObjectBindingPattern(name) || bundled.isArrayBindingPattern(name)) {
    for (const element of name.elements) {
      if (!bundled.isBindingElement(element)) continue;
      if (element.propertyName && bundled.isComputedPropertyName(element.propertyName)) {
        reads.push(element.propertyName.expression.getText(source));
      }
      if (element.initializer) reads.push(element.initializer.getText(source));
      collectBindingInfo(element.name, source, names, reads);
    }
  }
}

// A `v-for` or `#each` binding arrives as text in the component markup, not as part of the program, so
// it is parsed on its own. The bundled compiler parses it because the native syntax adapter has no
// parser: `ts.createSourceFile` is absent under `--engine native`.
function analyzeBinding(binding: string): { names: Set<string>; reads: string[] } {
  const names = new Set<string>();
  const reads: string[] = [];
  const source = bundled.createSourceFile(
    'binding.ts',
    `function _(${binding}) {}`,
    bundled.ScriptTarget.Latest,
    false,
  );
  const [statement] = source.statements;
  if (statement && bundled.isFunctionDeclaration(statement)) {
    for (const parameter of statement.parameters) {
      if (parameter.initializer) reads.push(parameter.initializer.getText(source));
      collectBindingInfo(parameter.name, source, names, reads);
    }
  }
  return { names, reads };
}

// `items` in `items.value` or `{ active: items }` reads the binding, but the same text is only a name in
// `{ items: true }`, `row.items` or `{ get items() {} }`.
function identifierIsRead(node: Identifier): boolean {
  const parent = node.parent;
  if (!parent) return true;
  if (bundled.isPropertyAccessExpression(parent) && parent.name === node) return false;
  if (
    (bundled.isPropertyAssignment(parent) ||
      bundled.isMethodDeclaration(parent) ||
      bundled.isGetAccessorDeclaration(parent) ||
      bundled.isSetAccessorDeclaration(parent)) &&
    parent.name === node
  )
    return false;
  return !bundled.isQualifiedName(parent) && !bundled.isTypeNode(parent);
}

// `items.length`, the supplemental count a page may show without serving it in its document.
function readsLength(node: Identifier): boolean {
  const access = node.parent;
  return Boolean(
    access && bundled.isPropertyAccessExpression(access) && access.expression === node && access.name.text === 'length',
  );
}

/**
 * Whether a markup expression reads the binding `name`: undefined when the expression does not parse, such as a
 * Svelte `{#if}` block, so the caller keeps its text check.
 */
function expressionReadsName(expression: string, name: string, ignoreCount: boolean): boolean | undefined {
  const source = bundled.createSourceFile('markup.ts', `(${expression});`, bundled.ScriptTarget.Latest, true);
  const [statement] = source.statements;
  if (
    !statement ||
    !bundled.isExpressionStatement(statement) ||
    !bundled.isParenthesizedExpression(statement.expression)
  )
    return;
  let found = false;
  const visit = (node: Node): void => {
    if (found) return;
    if (
      bundled.isIdentifier(node) &&
      node.text === name &&
      identifierIsRead(node) &&
      !(ignoreCount && readsLength(node))
    )
      found = true;
    else bundled.forEachChild(node, visit);
  };
  visit(statement.expression.expression);
  return found;
}

function unshadowedVueMarkup(markup: string, name: string): string {
  let result = markup;
  const vFor = /<([A-Za-z][\w:-]*)\b[^>]*\bv-for\s*=\s*(?:"([^"]*)"|'([^']*)')[^>]*>/g;
  for (let match = vFor.exec(result); match; match = vFor.exec(result)) {
    const expr = match[2] ?? match[3] ?? '';
    const sep = /\s+(?:in|of)\s+/.exec(expr);
    if (!sep) continue;
    const lhs = expr.slice(0, sep.index).trim();
    const binding = lhs.startsWith('(') && lhs.endsWith(')') ? lhs.slice(1, -1) : lhs;
    const { names, reads } = analyzeBinding(binding);
    const rhs = expr.slice(sep.index + sep[0].length);
    if (names.has(name)) {
      const afterOpen = match.index + match[0].length;
      const end = match[0].endsWith('/>') ? afterOpen : closingTagEnd(result, match[1], afterOpen);
      result = `${result.slice(0, match.index)}{{ ${rhs} }}${result.slice(end)}`;
      vFor.lastIndex = match.index + rhs.length + 6;
      continue;
    }
    const quote = match[3] !== undefined ? "'" : '"';
    const sanitized = [...reads, rhs].join(', ');
    const opening = match[0].replace(/\bv-for\s*=\s*(?:"[^"]*"|'[^']*')/, `v-for=${quote}${sanitized}${quote}`);
    result = `${result.slice(0, match.index)}${opening}${result.slice(match.index + match[0].length)}`;
    vFor.lastIndex = match.index + opening.length;
  }
  return result;
}

function closingEachEnd(markup: string, from: number): number {
  const blockToken = /\{(#each\b|\/each\s*\})/g;
  blockToken.lastIndex = from;
  let depth = 1;
  for (let token = blockToken.exec(markup); token; token = blockToken.exec(markup)) {
    if (token[1].startsWith('#')) depth++;
    else depth--;
    if (depth === 0) return token.index + token[0].length;
  }
  return markup.length;
}

function splitEachClause(clause: string): { binding: string; key?: string } {
  const trimmed = clause.trimEnd();
  if (!trimmed.endsWith(')')) return { binding: trimmed };
  let depth = 0;
  for (let i = trimmed.length - 1; i >= 0; i--) {
    if (trimmed[i] === ')') depth++;
    else if (trimmed[i] === '(') {
      depth--;
      if (depth === 0) return { binding: trimmed.slice(0, i).trimEnd(), key: trimmed.slice(i + 1, -1) };
    }
  }
  return { binding: trimmed };
}

function unshadowedSvelteMarkup(markup: string, name: string): string {
  let result = markup;
  const eachOpen = /\{#each\s+([\s\S]*?)\s+as\s+((?:[^{}]|\{[^{}]*\})+)\}/g;
  for (let match = eachOpen.exec(result); match; match = eachOpen.exec(result)) {
    const [, collection, clause] = match;
    const { binding, key } = splitEachClause(clause);
    const { names, reads } = analyzeBinding(binding);
    if (names.has(name)) {
      const end = closingEachEnd(result, match.index + match[0].length);
      result = `${result.slice(0, match.index)}{${collection}}${result.slice(end)}`;
      eachOpen.lastIndex = match.index + collection.length + 2;
      continue;
    }
    const expressions = [collection, ...reads, ...(key ? [key] : [])].map((expr) => `{${expr}}`).join('');
    result = `${result.slice(0, match.index)}${expressions}${result.slice(match.index + match[0].length)}`;
    eachOpen.lastIndex = match.index + expressions.length;
  }
  return result;
}

function unshadowedMarkup(markup: string, dialect: 'svelte' | 'vue', name: string): string {
  if (dialect === 'vue' && markup.includes('v-for')) return unshadowedVueMarkup(markup, name);
  if (dialect === 'svelte' && markup.includes('{#each')) return unshadowedSvelteMarkup(markup, name);
  return markup;
}

/** Whether markup reads `name` in an expression, not just as text. */
function markupReads(markup: string, dialect: 'svelte' | 'vue', name: string, ignoreCount = false): boolean {
  const word = `(?<![\\w$.])${name.replaceAll('$', '\\$')}(?![\\w$])`;
  const value = new RegExp(word);
  const count = ignoreCount ? new RegExp(`${word}\\s*(?:\\?\\.|\\.)\\s*length(?![\\w$])`, 'g') : undefined;
  return markupExpressions(unshadowedMarkup(markup, dialect, name), dialect).some((expression) => {
    const code = expression.replaceAll(QUOTED_STRING, "''");
    // The text check is a cheap gate; the parsed check then drops property keys and member names.
    if (!value.test(code)) return false;
    return expressionReadsName(code, name, ignoreCount) ?? value.test(count ? code.replaceAll(count, '') : code);
  });
}

/** Whether a state's initial value holds no content yet: none, a literal, or an empty array or object. */
function startsEmpty(initial: Expression | undefined): boolean {
  if (!initial) return true;
  const value = unwrapExpression(initial);
  if (ts.isArrayLiteralExpression(value)) return !value.elements.length;
  if (ts.isObjectLiteralExpression(value)) return !value.properties.length;
  return isLiteralValue(value);
}

function excludeSetupPopulated(
  states: Set<string>,
  sourceFile: SourceFile,
  stateWrite: (node: Node) => { state: string; value: Expression } | undefined,
): void {
  const prefilled = new Set<string>();
  for (const statement of sourceFile.statements) {
    // A Svelte legacy reactive assignment at script scope also runs on the server.
    const setup = ts.isLabeledStatement(statement) && statement.label.text === '$' ? statement.statement : statement;
    if (!ts.isExpressionStatement(setup)) continue;
    const write = stateWrite(unwrapExpression(setup.expression));
    if (!write) continue;
    if (startsEmpty(write.value)) prefilled.delete(write.state);
    else prefilled.add(write.state);
  }
  for (const state of prefilled) states.delete(state);
}

/** The body of a lifecycle hook's callback, such as `onMount(async () => { ... })` or `onMounted(fetchPosts)`. */
function hookCallbackBody(call: CallExpression): Block | Expression | undefined {
  const callback = unwrapExpression(call.arguments[0]);
  if (!callback) return;
  if (ts.isArrowFunction(callback) || ts.isFunctionExpression(callback)) return callback.body;
  // A named callback declared in the same script: `onMounted(populate)`.
  if (ts.isIdentifier(callback)) return topLevelFunctions(callback.getSourceFile()).get(callback.text);
}

const functionsBySource = new WeakMap<SourceFile, Map<string, Block | Expression>>();

/** The bodies of the functions a component's script declares at its top level, by name. */
function topLevelFunctions(sourceFile: SourceFile): Map<string, Block | Expression> {
  const cached = functionsBySource.get(sourceFile);
  if (cached) return cached;
  const functions = new Map<string, Block | Expression>();
  for (const statement of sourceFile.statements) {
    if (ts.isFunctionDeclaration(statement) && statement.name && statement.body) {
      functions.set(statement.name.text, statement.body);
      continue;
    }
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      const init = unwrapExpression(declaration.initializer);
      if (
        ts.isIdentifier(declaration.name) &&
        init &&
        (ts.isArrowFunction(init) || ts.isFunctionExpression(init)) &&
        init.body
      )
        functions.set(declaration.name.text, init.body);
    }
  }
  functionsBySource.set(sourceFile, functions);
  return functions;
}

/** One scan of a component script for client-only fetches. */
interface ClientFetchScan {
  sourceFile: SourceFile;
  /** The body of a lifecycle hook's callback, when `call` is one of its registrations. */
  mountBody: (call: CallExpression) => Block | Expression | undefined;
  stateWrite: StateWrite;
  isFetch: (callee: Expression) => boolean;
  checker: CheckerAdapter;
  visit: (found: ClientFetch) => void;
}

/**
 * Each fetch that fills rendered state from a mount callback the script reaches, including the callbacks of local
 * helpers it calls. A helper the component never calls is not visited.
 */
function forEachClientFetch({ sourceFile, mountBody, stateWrite, isFetch, checker, visit }: ClientFetchScan): void {
  const functions = topLevelFunctions(sourceFile);
  const inspected = new Set<Block | Expression>();
  const inspect = (body: Block | Expression): void => {
    if (inspected.has(body)) return;
    inspected.add(body);
    const found = contentFetch(body, stateWrite, isFetch, checker);
    if (found) visit(found);
    // A helper the hook body calls runs in the browser too, so its fetch fills the same state.
    const helperCalls = (node: Node): void => {
      ts.forEachChild(node, (child) => {
        // An inner function runs only when something calls it, which contentFetch already checks.
        if (ts.isFunctionLike(child)) return;
        if (ts.isCallExpression(child)) {
          const callee = unwrapExpression(child.expression);
          const helper = callee && ts.isIdentifier(callee) ? functions.get(callee.text) : undefined;
          if (helper) inspect(helper);
        }
        helperCalls(child);
      });
    };
    helperCalls(body);
  };
  const followedFunctions = new Set<string>();
  const follow = (node: Node): void => {
    if (ts.isFunctionLike(node)) return;
    if (ts.isCallExpression(node)) {
      const body = mountBody(node);
      if (body) inspect(body);
      const callee = unwrapExpression(node.expression);
      const helper = callee && ts.isIdentifier(callee) ? functions.get(callee.text) : undefined;
      if (callee && ts.isIdentifier(callee) && helper && !followedFunctions.has(callee.text)) {
        followedFunctions.add(callee.text);
        // Setup code runs on the server, so only a hook it registers makes its fetch client-only.
        follow(helper);
      }
    }
    ts.forEachChild(node, follow);
  };
  sourceFile.statements.forEach(follow);
}

/** The node a finding about the whole component points at: its first script statement. */
function firstScriptStatement(sourceFile: SourceFile): Node | undefined {
  const [first] = sourceFile.statements;
  if (!first) return undefined;
  // The empty export after the component text is the script's last statement, never one the author wrote, so it
  // is the anchor only for a script that holds no statement but a comment.
  if (sourceFile.statements.length > 1) return first;
  return ts.isExportDeclaration(first) ? first : undefined;
}

export {
  clearManifestDependenciesCache,
  componentMarkup,
  componentMarkupOutcome,
  excludeSetupPopulated,
  firstScriptStatement,
  forEachClientFetch,
  hookCallbackBody,
  markupReads,
  packageDependsOn,
  packageRootOf,
  readText,
  readTextOutcome,
  rendersHeadComponent,
  scriptComponent,
  startsEmpty,
};
