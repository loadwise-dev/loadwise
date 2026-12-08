// Shared by the Nuxt and SvelteKit route rules: where a component sits in its package, what its package depends on,
// and the markup around its script blocks, which the virtual script blanks out.
import path from 'node:path';
import * as bundled from 'typescript';
import { templateDocument } from '../../../accessibility/template-elements.js';
import { componentOfScript } from '../../../shared/analysis/component-scripts.js';
import { readBoundedSource } from '../../../shared/system/component-source.js';
import { ts, withSyntax } from '../../engine/compiler.js';
import { staticPropertyName, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { Block, CallExpression, Expression, Node, SourceFile } from 'typescript';
import { isLiteralValue } from './client-fetched-content.js';
import { nearestPackageRoot, packagePath } from './next-routes.js';

// A component whose name says it writes the document head, such as `<Seo>`, `<MetaTags>` or `<PageHead>`.
const HEAD_COMPONENT = /<([A-Z][\w.]*)/g;
const HEAD_WORDS = new Set(['seo', 'meta', 'head', 'title']);
const COMPONENT_WORD_BOUNDARY = /[._\d]+|(?<=[a-z])(?=[A-Z])|(?<=[A-Z])(?=[A-Z][a-z])/;
// Expressions in markup: Svelte `{…}` blocks, Vue `{{ … }}` interpolations and bound or directive attributes.
const SVELTE_EXPRESSION = /\{([^{}]*(?:\{[^{}]*\}[^{}]*)*)\}/g;
const VUE_INTERPOLATION = /\{\{([\s\S]*?)\}\}/g;
const VUE_BOUND_ATTRIBUTE = /\s(?::[\w.:-]+|v-[\w.:-]+|#[\w.-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')/g;
// Quoted strings inside a markup expression, which render constant text rather than reading a name.
const QUOTED_STRING = /'(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*"/g;
const DEPENDENCY_FIELDS = ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies'];

const dependenciesByRoot = new Map<string, Set<string>>();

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

/** Whether the package that holds `fileName` depends on `name`. */
function packageDependsOn(fileName: string, name: string): boolean {
  const root = nearestPackageRoot(path.dirname(path.resolve(fileName)));
  return root !== undefined && manifestDependencies(root).has(name);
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

function readText(fileName: string): string | undefined {
  try {
    return readBoundedSource(fileName, 'Project', true);
  } catch {
    return undefined;
  }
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

/** A component's markup with its scripts, styles and comments removed, or undefined when it cannot be read. */
function componentMarkup(fileName: string): string | undefined {
  let text: string;
  try {
    text = readBoundedSource(fileName, fileName.toLowerCase().endsWith('.svelte') ? 'Svelte' : 'Vue', true);
  } catch {
    return undefined;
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
      if (openingEnd === -1) return markup.join('');
      opener.lastIndex = openingEnd + 1;
      if (text[openingEnd - 1] === '/') {
        cursor = opener.lastIndex;
        continue;
      }
    }
    const closingTag = start[1]?.toLowerCase() === 'script' ? scriptEnd : start[1] ? styleEnd : commentEnd;
    closingTag.lastIndex = opener.lastIndex;
    if (!closingTag.exec(text)) return markup.join('');
    cursor = opener.lastIndex = closingTag.lastIndex;
  }
  markup.push(text.slice(cursor));
  return markup.join('');
}

function isSvelteElement(tagName: string | undefined): boolean {
  if (!tagName) return false;
  if (tagName.startsWith('svelte:')) return ['svelte:body', 'svelte:document', 'svelte:window'].includes(tagName);
  return /^[a-z][\w:-]*$/.test(tagName);
}

function isEventAttribute(name: string, dialect: 'svelte' | 'vue', tagName?: string): boolean {
  if (dialect === 'svelte')
    return name.startsWith('on:') || (name.length > 2 && name.startsWith('on') && isSvelteElement(tagName));
  return name.startsWith('@') || name === 'v-on' || name.startsWith('v-on:') || /^(?::|v-bind:)on[A-Z]/.test(name);
}

function eventSpreadRanges(markup: string, start: number, end: number, tagName?: string): [number, number][] {
  if (!isSvelteElement(tagName)) return [];
  const inner = markup.slice(start + 1, end - 1);
  const prefix = /^\s*\.\.\.\s*(?=\{)/.exec(inner)?.[0];
  if (!prefix) return [];
  const offset = start + prefix.length;
  return withSyntax(bundled, () => {
    const code = '(' + inner.slice(prefix.length) + ')';
    const source = bundled.createSourceFile('svelte-spread.ts', code, bundled.ScriptTarget.Latest, true);
    const [statement] = source.statements;
    if (!statement || !ts.isExpressionStatement(statement)) return [];
    const value = unwrapExpression(statement.expression);
    if (!ts.isObjectLiteralExpression(value)) return [];
    const ranges: [number, number][] = [];
    for (const property of value.properties) {
      const name = staticPropertyName(property.name);
      if (name && isEventAttribute(name, 'svelte', tagName))
        ranges.push([offset + property.getStart(source), offset + property.end]);
    }
    return ranges;
  });
}

// Event callback expressions never contribute to the document's rendered content.
function renderedComponentMarkup(fileName: string, dialect: 'svelte' | 'vue'): string | undefined {
  const markup = componentMarkup(fileName);
  if (markup === undefined) return undefined;
  const parts: string[] = [];
  let cursor = 0;
  const omit = (start: number, end: number) => {
    parts.push(markup.slice(cursor, start), ' ');
    cursor = end;
  };
  try {
    templateDocument(fileName, markup, dialect, {
      observers: {
        attribute(name, start, end, tagName) {
          if (name === '...' && dialect === 'svelte') {
            for (const [from, to] of eventSpreadRanges(markup, start, end, tagName)) omit(from, to);
          } else if (isEventAttribute(name, dialect, tagName)) omit(start, end);
        },
      },
    });
  } catch {
    // An incomplete template view cannot establish whether a state reference renders.
    return undefined;
  }
  parts.push(markup.slice(cursor));
  return parts.join('');
}

function rendersHeadComponent(markup: string): boolean {
  for (const [, name] of markup.matchAll(HEAD_COMPONENT)) {
    const words = name.toLowerCase() === 'metatags' ? ['meta'] : name.split(COMPONENT_WORD_BOUNDARY);
    const lastWord = words.at(-1)?.toLowerCase();
    if (lastWord && HEAD_WORDS.has(lastWord)) return true;
  }
  return false;
}

function markupExpressions(markup: string, dialect: 'svelte' | 'vue'): string[] {
  if (dialect === 'svelte') return [...markup.matchAll(SVELTE_EXPRESSION)].map(([, expression]) => expression);
  return [
    ...[...markup.matchAll(VUE_INTERPOLATION)].map(([, expression]) => expression),
    ...[...markup.matchAll(VUE_BOUND_ATTRIBUTE)].map(([, double, single]) => double ?? single),
  ];
}

/** Whether markup reads `name` in an expression, not just as text. */
function markupReads(markup: string, dialect: 'svelte' | 'vue', name: string, ignoreCount = false): boolean {
  const word = `(?<![\\w$.])${name.replaceAll('$', '\\$')}(?![\\w$])`;
  const value = new RegExp(word);
  const count = ignoreCount ? new RegExp(`${word}\\s*(?:\\?\\.|\\.)\\s*length(?![\\w$])`, 'g') : undefined;
  return markupExpressions(markup, dialect).some((expression) => {
    const code = expression.replaceAll(QUOTED_STRING, "''");
    return value.test(count ? code.replaceAll(count, '') : code);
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

/** The block body of a lifecycle hook's callback, such as `onMount(async () => { ... })`. */
function hookCallbackBody(call: CallExpression): Block | undefined {
  const callback = unwrapExpression(call.arguments[0]);
  if (callback && (ts.isArrowFunction(callback) || ts.isFunctionExpression(callback)) && ts.isBlock(callback.body))
    return callback.body;
}

/** The node a finding about the whole component points at: its first script statement. */
function firstScriptStatement(sourceFile: SourceFile): Node | undefined {
  // The empty export after the component text is the script's last statement, never one the author wrote.
  const [first] = sourceFile.statements;
  return first === sourceFile.statements.at(-1) ? undefined : first;
}

export {
  excludeSetupPopulated,
  componentMarkup,
  firstScriptStatement,
  hookCallbackBody,
  markupReads,
  packageDependsOn,
  packageRootOf,
  readText,
  renderedComponentMarkup,
  rendersHeadComponent,
  scriptComponent,
  startsEmpty,
};
