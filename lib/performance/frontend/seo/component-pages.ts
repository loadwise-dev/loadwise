// Shared by the Nuxt and SvelteKit route rules: where a component sits in its package, what its package depends on,
// and the markup around its script blocks, which the virtual script blanks out.
import fs from 'node:fs';
import path from 'node:path';
import { componentOfScript } from '../../../shared/analysis/component-scripts.js';
import { readComponentSource } from '../../../shared/system/component-source.js';
import { ts } from '../../engine/compiler.js';
import { unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { Block, CallExpression, Expression, Node, SourceFile } from 'typescript';
import { isLiteralValue } from './client-fetched-content.js';
import { nearestPackageRoot, packagePath } from './next-routes.js';

const NON_MARKUP = /<(script|style)\b[^>]*>[\s\S]*?<\/\1\s*>|<!--[\s\S]*?-->/gi;
// A component whose name says it writes the document head, such as `<Seo>`, `<MetaTags>` or `<PageHead>`.
const HEAD_COMPONENT = /<([A-Z][\w.]*)/g;
const HEAD_COMPONENT_NAME = /seo|meta|head|title/i;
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
    const manifest = JSON.parse(fs.readFileSync(path.join(root, 'package.json'), 'utf8'));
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
    return fs.readFileSync(fileName, 'utf8');
  } catch {
    return undefined;
  }
}

/** A component's markup with its scripts, styles and comments removed, or undefined when it cannot be read. */
function componentMarkup(fileName: string): string | undefined {
  let text: string;
  try {
    text = readComponentSource(fileName, fileName.toLowerCase().endsWith('.svelte') ? 'Svelte' : 'Vue');
  } catch {
    return undefined;
  }
  return text.replaceAll(NON_MARKUP, ' ');
}

function rendersHeadComponent(markup: string): boolean {
  return [...markup.matchAll(HEAD_COMPONENT)].some(([, name]) => HEAD_COMPONENT_NAME.test(name));
}

function markupExpressions(markup: string, dialect: 'svelte' | 'vue'): string[] {
  if (dialect === 'svelte') return [...markup.matchAll(SVELTE_EXPRESSION)].map(([, expression]) => expression);
  return [
    ...[...markup.matchAll(VUE_INTERPOLATION)].map(([, expression]) => expression),
    ...[...markup.matchAll(VUE_BOUND_ATTRIBUTE)].map(([, double, single]) => double ?? single),
  ];
}

/** Whether markup reads `name` in an expression, not just as text. */
function markupReads(markup: string, dialect: 'svelte' | 'vue', name: string): boolean {
  const word = new RegExp(`(?<![\\w$.])${name.replaceAll('$', '\\$')}(?![\\w$])`);
  return markupExpressions(markup, dialect).some((expression) => word.test(expression.replaceAll(QUOTED_STRING, "''")));
}

/** Whether a state's initial value holds no content yet: none, a literal, or an empty array or object. */
function startsEmpty(initial: Expression | undefined): boolean {
  if (!initial) return true;
  const value = unwrapExpression(initial);
  if (ts.isArrayLiteralExpression(value)) return !value.elements.length;
  if (ts.isObjectLiteralExpression(value)) return !value.properties.length;
  return isLiteralValue(value);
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
  componentMarkup,
  firstScriptStatement,
  hookCallbackBody,
  markupReads,
  packageDependsOn,
  packageRootOf,
  readText,
  rendersHeadComponent,
  scriptComponent,
  startsEmpty,
};
