// Nuxt page rules, read from the script of a `pages/**/*.vue` (or `app/pages/**/*.vue` in Nuxt 4):
// - nuxt-missing-route-metadata: the page sets no title through `useHead`, `useSeoMeta` or the
//   `<Title>` component, and neither `app.vue`, a layout, a plugin nor `nuxt.config` sets one site-wide.
// - nuxt-client-fetched-page-content: the page fills a rendered ref from a fetch inside `onMounted`, which runs only
//   in the browser, so the server HTML that crawlers and link previews read lacks that content.
import fs from 'node:fs';
import path from 'node:path';
import * as bundled from 'typescript';
import { componentOfScript } from '../../../shared/analysis/component-scripts.js';
import { ts, withSyntax } from '../../engine/compiler.js';
import {
  isUnshadowedGlobal,
  constInitializer,
  staticPropertyName,
  unwrapExpression,
} from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter, SymbolAdapter } from '../../../shared/types.js';
import type {
  Expression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  ShorthandPropertyAssignment,
  SourceFile,
} from 'typescript';
import { importedName, isVueImport } from '../frontend-helpers.js';
import { CLIENT_FETCH_REASON, componentWrite, isCredentialName } from './client-fetched-content.js';
import {
  componentMarkup,
  componentMarkupOutcome,
  excludeSetupPopulated,
  firstScriptStatement,
  forEachClientFetch,
  hookCallbackBody,
  markupReads,
  packageDependsOn,
  packageRootOf,
  readTextOutcome,
  rendersHeadComponent,
  scriptComponent,
  startsEmpty,
  stripHtmlTags,
  stripMarkupRanges,
} from './component-pages.js';
import { hasPrivateSegment, inPrivatePackage } from './next-routes.js';
import { isNuxtGlobal, NUXT_MODULES } from './nuxt-globals.js';
import { configObject } from './nuxt-sitewide-noindex.js';
import { propertyValue } from './sitewide-noindex.js';

const PAGE = /^(?:app\/)?pages\/(.+)\.vue$/i;
const HEAD_CALLS = new Set([
  'useHead',
  'useHeadSafe',
  'useSeoMeta',
  'useServerHead',
  'useServerHeadSafe',
  'useServerSeoMeta',
  'useContentHead',
]);
const TITLE_COMPONENT = /<(?:Title|Head)[\s>/]/;
// Modules that give every route a title from the site config.
const SEO_MODULES = new Set(['@nuxtjs/seo', 'nuxt-seo-utils', 'nuxt-seo-kit', '@nuxtjs/seo-kit']);
const CONFIG_NAMES = ['nuxt.config.ts', 'nuxt.config.js', 'nuxt.config.mjs', 'nuxt.config.mts'];
// Files that wrap every page: the root component, layouts and plugins, in a Nuxt 3 or Nuxt 4 (`app/`) layout.
const SITE_WIDE_FILES = ['app.vue', 'app/app.vue'];
const SITE_WIDE_FOLDERS = ['plugins', 'app/plugins'];
const CLIENT_PLUGIN = /\.client\.[cm]?[jt]s$/i;
const LAYOUT_FOLDERS = ['layouts', 'app/layouts'];
const sourcesByProgram = new WeakMap<ProgramAdapter, Map<string, SourceFile>>();

interface NuxtPage {
  component: string;
  root: string;
  // The `pages` directory and the page's path segments under it.
  pagesDirectory: string;
  segments: string[];
}

function nuxtConfigObject(file: string, text: string): ObjectLiteralExpression | undefined {
  return configObject(bundled.createSourceFile(file, text, bundled.ScriptTarget.Latest, true));
}

function nuxtSrcDir(root: string): string | undefined {
  for (const name of CONFIG_NAMES) {
    const outcome = readTextOutcome(path.join(root, name));
    if (outcome.status !== 'ok') continue;
    const found = withSyntax(bundled, () => {
      const config = nuxtConfigObject(path.join(root, name), outcome.text);
      const srcDir = config && propertyValue(config, 'srcDir');
      if (!srcDir || !bundled.isStringLiteralLike(srcDir)) return;
      // Nuxt resolves `srcDir` against the project root, so an absolute value names a folder of the package.
      const resolved = path.isAbsolute(srcDir.text) ? path.relative(root, path.resolve(srcDir.text)) : srcDir.text;
      return resolved
        .replaceAll('\\', '/')
        .replace(/^\.\//, '')
        .replaceAll(/^\/+|\/+$/g, '');
    });
    if (found !== undefined) return found;
  }
}

function nuxtPage(sourceFile: SourceFile): NuxtPage | undefined {
  const page = scriptComponent(sourceFile, '.vue');
  if (!page) return undefined;
  const root = packageRootOf(page.component);
  if (!root || !packageDependsOn(page.component, 'nuxt')) return undefined;
  const srcDir = nuxtSrcDir(root);
  const relative =
    srcDir && page.scoped.toLowerCase().startsWith(`${srcDir.toLowerCase()}/`)
      ? page.scoped.slice(srcDir.length + 1)
      : page.scoped;
  const match = PAGE.exec(relative);
  if (!match) return undefined;
  const segments = match[1].split('/');
  if (hasPrivateSegment(segments) || inPrivatePackage(page.component)) return undefined;
  const pagesDirectory = page.component.slice(0, page.component.length - match[1].length - '.vue'.length - 1);
  return { component: page.component, root, pagesDirectory, segments };
}

function pageRoutePath(segments: readonly string[]): string {
  const parts = segments.map((segment) => (segment.startsWith('[') ? '*' : segment));
  if (parts.at(-1) === 'index') parts.pop();
  return `/${parts.join('/')}`;
}

// A trailing `*` matches the rest of the path at any depth and, like URL patterns, may match nothing, so `/shop/*`
// covers both `/shop` and `/shop/item`. `/**` covers the same routes segment by segment.
function routeRuleMatches(pattern: string, routePath: string): boolean {
  if (pattern === '/**' || pattern === routePath) return true;
  if (pattern.endsWith('/*')) {
    const prefix = pattern.slice(0, -2);
    return routePath === prefix || routePath.startsWith(`${prefix}/`);
  }
  if (pattern.endsWith('/**')) {
    const prefix = pattern.slice(0, -3);
    return routePath === prefix || routePath.startsWith(`${prefix}/`);
  }
  return false;
}

// The more specific pattern decides a route rule: an exact route, then `/prefix/**` over `/*`, over `/**`.
function routeRuleSpecificity(pattern: string): number {
  if (!pattern.includes('*')) return 3;
  if (pattern.endsWith('/**')) return 2;
  return 1;
}

// A route rule's `ssr` value after the config layers and the matching patterns are merged: the highest-priority
// layer that sets the pattern decides it, and the most specific matching pattern decides the route. A production
// layer that sets `ssr: true` therefore re-enables a page a base layer turns off.
function routeRuleSsr(layers: readonly ObjectLiteralExpression[], routePath: string): boolean | undefined {
  const decided = new Map<string, boolean>();
  for (const layer of layers) {
    const routeRules = propertyValue(layer, 'routeRules');
    if (!routeRules || !bundled.isObjectLiteralExpression(routeRules)) continue;
    for (const property of routeRules.properties) {
      if (!bundled.isPropertyAssignment(property)) continue;
      const key = staticPropertyName(property.name);
      if (!key || !routeRuleMatches(key, routePath) || decided.has(key)) continue;
      const ruleConfig = unwrapExpression(property.initializer);
      const ssr = ruleConfig && propertyValue(ruleConfig, 'ssr');
      if (ssr?.kind === bundled.SyntaxKind.FalseKeyword) decided.set(key, false);
      else if (ssr?.kind === bundled.SyntaxKind.TrueKeyword) decided.set(key, true);
    }
  }
  const [pattern] = [...decided.keys()].sort(
    (left, right) => routeRuleSpecificity(right) - routeRuleSpecificity(left) || right.length - left.length,
  );
  return pattern === undefined ? undefined : decided.get(pattern);
}

function nuxtConfigEnvironment(config: ObjectLiteralExpression): string {
  const envName = propertyValue(config, 'envName');
  return envName && bundled.isStringLiteralLike(envName) ? envName.text : 'production';
}

function nuxtLayerConfigs(config: ObjectLiteralExpression): ObjectLiteralExpression[] {
  const env = nuxtConfigEnvironment(config);
  const envRoot = propertyValue(config, '$env');
  const envEntry = envRoot && bundled.isObjectLiteralExpression(envRoot) ? propertyValue(envRoot, env) : undefined;
  const dollarEntry = propertyValue(config, `$${env}`);
  return [envEntry, dollarEntry, config].filter(
    (entry): entry is ObjectLiteralExpression => entry !== undefined && bundled.isObjectLiteralExpression(entry),
  );
}

function nuxtSsrDisabled(root: string, segments?: readonly string[]): boolean {
  return CONFIG_NAMES.some((name) => {
    const file = path.join(root, name);
    const outcome = readTextOutcome(file);
    if (outcome.status !== 'ok') return false;
    return withSyntax(bundled, () => {
      const config = nuxtConfigObject(file, outcome.text);
      if (!config) return false;
      const layers = nuxtLayerConfigs(config);
      for (const layer of layers) {
        const ssr = propertyValue(layer, 'ssr');
        if (ssr?.kind === bundled.SyntaxKind.FalseKeyword) return true;
        if (ssr?.kind === bundled.SyntaxKind.TrueKeyword) break;
      }
      if (!segments) return false;
      return routeRuleSsr(layers, pageRoutePath(segments)) === false;
    });
  });
}

function configDisablesSsr(page: NuxtPage): boolean {
  return nuxtSsrDisabled(page.root, page.segments);
}

function hasSeoModule(config: ObjectLiteralExpression): boolean {
  const modules = propertyValue(config, 'modules');
  if (!modules || !bundled.isArrayLiteralExpression(modules)) return false;
  return modules.elements.some((element) => {
    const value = unwrapExpression(element);
    if (value && bundled.isStringLiteralLike(value) && SEO_MODULES.has(value.text)) return true;
    if (value && bundled.isArrayLiteralExpression(value)) {
      const first = unwrapExpression(value.elements[0]);
      return Boolean(first && bundled.isStringLiteralLike(first) && SEO_MODULES.has(first.text));
    }
    return false;
  });
}

// A component, layout or plugin that writes the head for every page.
function configWritesTitle(root: string): boolean {
  return CONFIG_NAMES.some((name) => {
    const file = path.join(root, name);
    const outcome = readTextOutcome(file);
    if (outcome.status !== 'ok') return outcome.status === 'unreadable';
    const configText = outcome.text;
    return withSyntax(bundled, () => {
      const config = configObject(bundled.createSourceFile(file, configText, bundled.ScriptTarget.Latest, true));
      if (!config) return false;
      if (hasSeoModule(config)) return true;
      const app = propertyValue(config, 'app');
      const head = app && propertyValue(app, 'head');
      return head !== undefined && canWriteTitle(head);
    });
  });
}

function selectedLayout(sourceFile: SourceFile, checker: CheckerAdapter): string | undefined {
  for (const statement of sourceFile.statements) {
    if (!ts.isExpressionStatement(statement) || !ts.isCallExpression(statement.expression)) continue;
    const call = statement.expression;
    const options = unwrapExpression(call.arguments[0]);
    if (!options || !isNuxtGlobal(call.expression, checker, 'definePageMeta')) continue;
    const layout = propertyValue(options, 'layout');
    if (layout === undefined) return 'default';
    if (layout.kind === ts.SyntaxKind.FalseKeyword) return undefined;
    // A layout name computed at runtime can select any layout, so it is no evidence that the page gets a title.
    if (ts.isStringLiteralLike(layout) && /^[\w-]+$/.test(layout.text)) return layout.text;
    return undefined;
  }
  return 'default';
}

function folderFiles(folder: string): string[] {
  try {
    return fs.readdirSync(folder).map((name) => path.join(folder, name));
  } catch {
    return [];
  }
}

// The layouts a page can select, by Nuxt layout name: the path under `layouts/` without its extension, with `index`
// dropped and repeated segments collapsed, so `layouts/desktop/default.vue` is `desktop-default`.
function layoutFiles(root: string, srcDir: string | undefined): Map<string, string> {
  const layouts = new Map<string, string>();
  const folders = new Set([
    ...LAYOUT_FOLDERS.map((folder) => path.join(root, folder)),
    ...(srcDir ? [path.join(root, srcDir, 'layouts')] : []),
  ]);
  for (const folder of folders) addLayoutFiles(folder, folder, layouts);
  return layouts;
}

function addLayoutFiles(folder: string, base: string, layouts: Map<string, string>): void {
  let entries: fs.Dirent[];
  try {
    entries = fs.readdirSync(folder, { withFileTypes: true });
  } catch {
    return;
  }
  for (const entry of entries) {
    const file = path.join(folder, entry.name);
    if (entry.isDirectory()) {
      addLayoutFiles(file, base, layouts);
      continue;
    }
    if (!entry.name.toLowerCase().endsWith('.vue')) continue;
    const segments = path
      .relative(base, file)
      .replace(/\.vue$/i, '')
      .split(path.sep);
    if (segments.at(-1) === 'index') segments.pop();
    const name = segments.filter((segment, index) => segment !== segments[index - 1]).join('-');
    if (!layouts.has(name)) layouts.set(name, file);
  }
}

// The app shell and server/shared plugins apply globally. Layouts contribute only when the page selects them.
function setsHeadSiteWide(root: string, layout: string | undefined, context: PerformanceRuleContext): boolean {
  if (configWritesTitle(root)) return true;
  const srcDir = nuxtSrcDir(root);
  const selected = layout === undefined ? undefined : layoutFiles(root, srcDir).get(layout);
  const files = [
    ...SITE_WIDE_FILES.map((name) => path.join(root, name)),
    ...(srcDir ? [path.join(root, srcDir, 'app.vue')] : []),
    ...SITE_WIDE_FOLDERS.flatMap((folder) => folderFiles(path.join(root, folder))).filter(
      (file) => !CLIENT_PLUGIN.test(file),
    ),
    ...(srcDir ? folderFiles(path.join(root, srcDir, 'plugins')).filter((file) => !CLIENT_PLUGIN.test(file)) : []),
    ...(selected ? [selected] : []),
  ];
  return files.some((file) => writesHead(file, context));
}

function programSource(file: string, program: ProgramAdapter): SourceFile | undefined {
  let sources = sourcesByProgram.get(program);
  if (!sources) {
    const candidates = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
    sources = new Map(
      candidates.map((source) => [path.resolve(componentOfScript(source.fileName) ?? source.fileName), source]),
    );
    sourcesByProgram.set(program, sources);
  }
  return sources.get(path.resolve(file));
}

function writesHead(file: string, { checker, program }: PerformanceRuleContext): boolean {
  const vue = file.endsWith('.vue');
  if (vue) {
    const markupOutcome = componentMarkupOutcome(file);
    if (markupOutcome.status === 'unreadable') return true;
    if (
      markupOutcome.status === 'ok' &&
      (TITLE_COMPONENT.test(markupOutcome.markup) || rendersHeadComponent(markupOutcome.markup))
    )
      return true;
  }
  const source = programSource(file, program);
  if (source) return setsPageTitle(source, checker);
  // A targeted scan may omit the shell's script. Parse syntax to avoid matching comments or titleless calls.
  const outcome = readTextOutcome(file);
  if (outcome.status !== 'ok') return outcome.status === 'unreadable';
  const sourceText = outcome.text;
  return withSyntax(bundled, () => {
    const parsed = bundled.createSourceFile(file, sourceText, bundled.ScriptTarget.Latest, true);
    return setsPageTitleSyntax(parsed);
  });
}

// `pages/shop.vue` renders `pages/shop/item.vue` inside its `<NuxtPage>`, so a title it sets covers the child.
function parentPageWritesHead({ pagesDirectory, segments }: NuxtPage, context: PerformanceRuleContext): boolean {
  return segments
    .slice(0, -1)
    .some((_, index) => writesHead(`${path.join(pagesDirectory, ...segments.slice(0, index + 1))}.vue`, context));
}

function isNonEmptyTitleValue(value: Expression | undefined, checker?: CheckerAdapter): boolean {
  const unwrapped = unwrapExpression(value);
  if (!unwrapped || ts.isVoidExpression(unwrapped) || unwrapped.kind === ts.SyntaxKind.NullKeyword) return false;
  if (checker && isUnshadowedGlobal(unwrapped, 'undefined', checker)) return false;
  if (!checker && ts.isIdentifier(unwrapped) && unwrapped.text === 'undefined') return false;
  if (ts.isStringLiteralLike(unwrapped) && unwrapped.text.trim() === '') return false;
  return true;
}

// The initializer of the binding behind an identifier: the checker's const declaration, or, in the syntax-only path
// that has no checker, a top-level `const` of the same file.
function bindingInitializer(identifier: Identifier, checker?: CheckerAdapter): Expression | undefined {
  if (checker) return constInitializer(identifier, checker);
  for (const statement of identifier.getSourceFile().statements) {
    if (!ts.isVariableStatement(statement) || !(statement.declarationList.flags & ts.NodeFlags.Const)) continue;
    for (const declaration of statement.declarationList.declarations)
      if (ts.isIdentifier(declaration.name) && declaration.name.text === identifier.text)
        return unwrapExpression(declaration.initializer);
  }
}

// The options a head composable reads, following a `const` it names so `useHead(metadata)` counts only when that
// object can supply a title. Options of unknown shape — a call, a parameter, an import — stay evidence of a title.
function headOptions(options: Expression | undefined, checker?: CheckerAdapter): Expression | undefined {
  let value = unwrapExpression(options);
  for (let depth = 0; value && ts.isIdentifier(value) && depth < 8; depth++) {
    const initializer = bindingInitializer(value, checker);
    if (!initializer) break;
    value = unwrapExpression(initializer);
  }
  return value;
}

// The value a shorthand property reads, such as `title` in `{ title }`.
function shorthandValue(property: ShorthandPropertyAssignment, checker?: CheckerAdapter): Expression | undefined {
  return bindingInitializer(property.name, checker);
}

function canWriteTitle(options: Expression | undefined, checker?: CheckerAdapter): boolean {
  const value = headOptions(options, checker);
  if (!value) return false;
  if (!ts.isObjectLiteralExpression(value)) return isNonEmptyTitleValue(value, checker);
  return value.properties.some((property) => {
    const name = property.name && staticPropertyName(property.name);
    if (name === undefined) return true;
    if (name !== 'title' && name !== 'titleTemplate') return false;
    if (ts.isShorthandPropertyAssignment(property)) {
      const initializer = shorthandValue(property, checker);
      // A binding of unknown value may still hold a title.
      return initializer === undefined || isNonEmptyTitleValue(initializer, checker);
    }
    if (!ts.isPropertyAssignment(property)) return true;
    const initializer = unwrapExpression(property.initializer);
    if (name === 'titleTemplate' && ts.isStringLiteralLike(initializer)) {
      return initializer.text.replaceAll(/%(?:s|separator)\b/gi, '').trim() !== '';
    }
    return isNonEmptyTitleValue(initializer, checker);
  });
}

function executableTitleCalls(sourceFile: SourceFile, matchesHeadCall: (node: Node) => boolean): boolean {
  const localFunctions = new Map<string, Node>();
  for (const statement of sourceFile.statements) {
    if (ts.isFunctionDeclaration(statement) && statement.name && statement.body) {
      localFunctions.set(statement.name.text, statement.body);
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
      ) {
        localFunctions.set(declaration.name.text, init.body);
      }
    }
  }
  const visitedFunctions = new Set<string>();
  const visit = (node: Node): boolean => {
    if (ts.isFunctionLike(node)) return false;
    if (ts.isIfStatement(node) && unwrapExpression(node.expression)?.kind === ts.SyntaxKind.FalseKeyword) {
      return Boolean(node.elseStatement && visit(node.elseStatement));
    }
    if (ts.isCallExpression(node)) {
      if (matchesHeadCall(node)) return true;
      const callee = unwrapExpression(node.expression);
      // Nuxt runs the callback passed to `defineNuxtPlugin`, so a head call inside it applies to every page.
      if (
        callee &&
        ts.isIdentifier(callee) &&
        callee.text === 'defineNuxtPlugin' &&
        node.arguments.some((argument) => {
          const callback = unwrapExpression(argument);
          return (
            (ts.isArrowFunction(callback) || ts.isFunctionExpression(callback)) &&
            Boolean(callback.body) &&
            visit(callback.body)
          );
        })
      )
        return true;
      const body = callee && ts.isIdentifier(callee) ? localFunctions.get(callee.text) : undefined;
      if (callee && ts.isIdentifier(callee) && body && !visitedFunctions.has(callee.text)) {
        visitedFunctions.add(callee.text);
        if (visit(body)) return true;
      }
    }
    return ts.forEachChild(node, visit) ?? false;
  };
  return sourceFile.statements.some(visit);
}

function setsPageTitleSyntax(sourceFile: SourceFile): boolean {
  return executableTitleCalls(sourceFile, (node) => {
    if (!ts.isCallExpression(node)) return false;
    const callee = unwrapExpression(node.expression);
    return Boolean(
      callee && ts.isIdentifier(callee) && HEAD_CALLS.has(callee.text) && canWriteTitle(node.arguments[0]),
    );
  });
}

// `definePageMeta({ title })` is route data. It only affects the document once a shell renders it.
function setsPageTitle(sourceFile: SourceFile, checker: CheckerAdapter): boolean {
  return executableTitleCalls(sourceFile, (node) => {
    if (!ts.isCallExpression(node)) return false;
    const callee = unwrapExpression(node.expression);
    if (!ts.isIdentifier(callee)) return false;
    const headCall = importedName(node.expression, checker, NUXT_MODULES) ?? callee.text;
    return (
      HEAD_CALLS.has(headCall) &&
      isNuxtGlobal(node.expression, checker, headCall) &&
      canWriteTitle(node.arguments[0], checker)
    );
  });
}

const NUXT_PAGE_HOST = /<NuxtPage[\s>/]/;

// Index just past the `<NuxtPage …>` or `</NuxtPage>` tag that starts at `start`, or -1 when none starts there. The
// two branches mirror the `<\/NuxtPage\s*>` and `<NuxtPage\b[^>]*>` patterns of the replacement this scan replaces.
function nuxtPageHostEnd(markup: string, start: number): number {
  const closing = '</NuxtPage';
  if (markup.startsWith(closing, start)) {
    let cursor = start + closing.length;
    while (cursor < markup.length && /\s/.test(markup[cursor])) cursor++;
    return markup[cursor] === '>' ? cursor + 1 : -1;
  }
  const opening = '<NuxtPage';
  if (!markup.startsWith(opening, start)) return -1;
  const after = start + opening.length;
  // The `\b` of the pattern: a word character continues a longer tag name, such as `<NuxtPages>`.
  if (after < markup.length && /[A-Za-z0-9_]/.test(markup[after])) return -1;
  const end = markup.indexOf('>', after);
  return end === -1 ? -1 : end + 1;
}

// A page's own markup: the `<NuxtPage>` host tags and every other tag removed, then trimmed. Only rendered text
// besides the nested-route host survives, so an empty result means the page renders nothing but its child routes.
function stripNestedPageMarkup(markup: string): string {
  const withoutHosts = stripMarkupRanges(markup, (start) => nuxtPageHostEnd(markup, start));
  return stripHtmlTags(withoutHosts).trim();
}

function onlyHostsNestedPages(markup: string): boolean {
  if (!NUXT_PAGE_HOST.test(markup)) return false;
  return stripNestedPageMarkup(markup) === '';
}

function checkNuxtRouteMetadata(sourceFile: SourceFile, page: NuxtPage, context: PerformanceRuleContext) {
  const markup = componentMarkup(page.component);
  if (!markup?.trim() || onlyHostsNestedPages(markup) || TITLE_COMPONENT.test(markup) || rendersHeadComponent(markup))
    return;
  if (
    setsPageTitle(sourceFile, context.checker) ||
    parentPageWritesHead(page, context) ||
    setsHeadSiteWide(page.root, selectedLayout(sourceFile, context.checker), context)
  )
    return;
  const node = firstScriptStatement(sourceFile);
  if (node)
    context.report(
      node,
      'nuxt-missing-route-metadata',
      "This Nuxt page sets no title, and neither `app.vue`, a layout, a plugin nor `nuxt.config` sets one for every page, so the route is served without a <title> and search results fall back to text the search engine picks. Call `useSeoMeta({ title: '…', description: '…' })` here, or set `app.head.titleTemplate` in `nuxt.config`.",
    );
}

// `ref(...)` or `shallowRef(...)` from Vue, imported or auto-imported, that starts without content, such as `ref([])`;
// `ref(await $fetch(url))` already renders its content on the server.
function emptyRefKind(expression: Expression | undefined, checker: CheckerAdapter): 'value' | 'array' | undefined {
  const call = unwrapExpression(expression);
  if (!call || !ts.isCallExpression(call) || !startsEmpty(call.arguments[0])) return;
  const isRef = isVueImport(call.expression, checker, 'ref') || isNuxtGlobal(call.expression, checker, 'ref');
  const first = call.arguments[0] && unwrapExpression(call.arguments[0]);
  if (isRef && first && ts.isArrayLiteralExpression(first)) return 'array';
  if (
    isRef ||
    isVueImport(call.expression, checker, 'shallowRef') ||
    isNuxtGlobal(call.expression, checker, 'shallowRef')
  )
    return 'value';
}

// Top-level `const items = ref([])` names of the page script.
function refNames(sourceFile: SourceFile, checker: CheckerAdapter) {
  const refs = new Map<string, 'value' | 'array'>();
  const symbols = new Map<string, SymbolAdapter | undefined>();
  for (const statement of sourceFile.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (!ts.isIdentifier(declaration.name) || isCredentialName(declaration.name.text)) continue;
      const kind = emptyRefKind(declaration.initializer, checker);
      if (kind) {
        refs.set(declaration.name.text, kind);
        symbols.set(declaration.name.text, checker.getSymbolAtLocation(declaration.name));
      }
    }
  }
  return { refs, symbols };
}

function onMountedBody(node: Node, checker: CheckerAdapter) {
  if (!ts.isCallExpression(node)) return;
  if (!isVueImport(node.expression, checker, 'onMounted') && !isNuxtGlobal(node.expression, checker, 'onMounted'))
    return;
  return hookCallbackBody(node, checker);
}

function checkNuxtClientFetch(sourceFile: SourceFile, page: NuxtPage, { checker, report }: PerformanceRuleContext) {
  const { refs: refKinds, symbols } = refNames(sourceFile, checker);
  const refs = new Set(refKinds.keys());
  if (!refs.size || configDisablesSsr(page)) return;
  const markup = componentMarkup(page.component);
  if (!markup) return;
  const refWrite = (node: Node) => {
    const write = componentWrite(node);
    if (!write) return;
    const { target, value, append } = write;
    if (!ts.isPropertyAccessExpression(target) || target.name.text !== 'value') return;
    const owner = unwrapExpression(target.expression);
    if (
      ts.isIdentifier(owner) &&
      refs.has(owner.text) &&
      symbols.get(owner.text) === checker.getSymbolAtLocation(owner) &&
      (!append || refKinds.get(owner.text) === 'array')
    )
      return { state: owner.text, value, append };
  };
  const isFetch = (callee: Node) =>
    isUnshadowedGlobal(callee, 'fetch', checker) || isNuxtGlobal(callee, checker, '$fetch');
  excludeSetupPopulated(refs, sourceFile, refWrite);
  if (!refs.size) return;
  forEachClientFetch({
    sourceFile,
    mountBody: (node) => onMountedBody(node, checker),
    stateWrite: refWrite,
    isFetch,
    checker,
    visit: (found) => {
      if (![...found.filledStates].some((state) => markupReads(markup, 'vue', state))) return;
      report(
        found.fetchCall,
        'nuxt-client-fetched-page-content',
        'This Nuxt page fetches the content it renders inside `onMounted`, which runs only in the browser, so the server HTML that crawlers and link previews read has none of it. Load it with `useFetch` or `useAsyncData` in the page setup instead, which fetch on the server and hand the data to the client.',
        CLIENT_FETCH_REASON,
      );
    },
  });
}

function checkNuxtPage(sourceFile: SourceFile, context: PerformanceRuleContext): void {
  const page = nuxtPage(sourceFile);
  if (!page) return;
  checkNuxtRouteMetadata(sourceFile, page, context);
  checkNuxtClientFetch(sourceFile, page, context);
}

export { checkNuxtPage, nuxtPage, nuxtSsrDisabled };
