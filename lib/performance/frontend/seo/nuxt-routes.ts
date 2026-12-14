// Nuxt page rules, read from the script of a `pages/**/*.vue` (or `app/pages/**/*.vue` in Nuxt 4):
// - nuxt-missing-route-metadata: the page sets no title through `useHead`, `useSeoMeta` or the
//   `<Title>` component, and neither `app.vue`, a layout, a plugin nor `nuxt.config` sets one site-wide.
// - nuxt-client-fetched-page-content: the page fills a rendered ref from a fetch inside `onMounted`, which runs only
//   in the browser, so the server HTML that crawlers and link previews read lacks that content.
import fs from 'node:fs';
import path from 'node:path';
import * as bundled from 'typescript';
import { componentOfScript, extractComponentScript } from '../../../shared/analysis/component-scripts.js';
import { normalizeSlashes } from '../../../shared/system/posix-path.js';
import { ts, withSyntax } from '../../../shared/analysis/compiler.js';
import { isUnshadowedGlobal, staticPropertyName, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter, SymbolAdapter } from '../../../shared/types.js';
import type { Expression, Node, ObjectLiteralExpression, SourceFile } from 'typescript';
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
  renderedComponentMarkup,
  rendersHeadComponent,
  scriptComponent,
  startsEmpty,
  stripHtmlTags,
  stripMarkupRanges,
} from './component-pages.js';
import { hasPrivateSegment, inPrivatePackage } from './next-routes.js';
import { envOverrideExpression, nuxtConfigFile, nuxtConfigValue, propertyExpression } from './nuxt-config.js';
import { configDisablesSsr } from './nuxt-route-rules.js';
import { leafPageRoute, routeDisablesServerRendering } from './nuxt-route-ssr.js';
import { isNuxtGlobal, NUXT_MODULES } from './nuxt-globals.js';
import { memoizeForScan } from './package-inventory.js';
import type { ScanMemo } from './package-inventory.js';
import { propertyValue } from './sitewide-noindex.js';

const DEFAULT_PAGE = /^(?:app\/)?pages\/(.+)\.vue$/i;
const DEFAULT_SOURCE_PAGE = /^pages\/(.+)\.vue$/i;
const HEAD_CALLS = new Set([
  'useHead',
  'useHeadSafe',
  'useSeoMeta',
  'useServerHead',
  'useServerHeadSafe',
  'useServerSeoMeta',
  'useContentHead',
]);
const NUXT_PAGE_HOST = /<NuxtPage[\s>/]/;
const TITLE_COMPONENT = /<(?:Title|Head)[\s>/]/;
// Modules that give every route a title from the site config.
const SEO_MODULES = new Set(['@nuxtjs/seo', 'nuxt-seo-utils', 'nuxt-seo-kit', '@nuxtjs/seo-kit']);
const CLIENT_PLUGIN = /\.client\.[cm]?[jt]sx?$/i;
const SCRIPT_EXTENSIONS = ['.ts', '.mts', '.cts', '.js', '.mjs', '.cjs'];
const ROOT_ALIAS_PREFIX = /^(?:~~|@@)\//;
const ALIAS_PREFIX = /^(?:~~|@@|~|@)\//;
const sourcesByProgram = new WeakMap<ProgramAdapter, Map<string, SourceFile>>();
const siteWideHeadByScan: ScanMemo<WeakMap<ProgramAdapter, boolean>> = new WeakMap();

interface NuxtPage {
  component: string;
  root: string;
  configFile?: string;
  sourceDirectory?: string;
  // The `pages` directory and the page's path segments under it.
  pagesDirectory: string;
  segments: string[];
}

function escapeRegExp(value: string): string {
  return value.replaceAll(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function normalizeRelativeSubdir(value: string): string | undefined {
  const cleaned = normalizeSlashes(value.trim())
    .replace(/^(?:\.\/)+/, '')
    .replaceAll(/^\/+|(?<!\/)\/+$/g, '');
  if (!cleaned || cleaned.split('/').some((segment) => segment === '..')) return undefined;
  return cleaned;
}

function nuxtPage(sourceFile: SourceFile): NuxtPage | undefined {
  const page = scriptComponent(sourceFile, '.vue');
  if (!page) return undefined;
  const root = packageRootOf(page.component);
  if (!root || !packageDependsOn(page.component, 'nuxt')) return undefined;
  const configFile = nuxtConfigFile(root);
  const sourceDirectory = configuredSourceDirectory(root, configFile);
  if (sourceDirectory === null) return undefined;
  const configuredPages = configuredDirectoryOption(configFile, 'pages');
  if (configuredPages === null) return undefined;
  const relativeTarget = sourceDirectory
    ? normalizeSlashes(path.relative(sourceDirectory, page.component))
    : page.scoped;
  const pattern = configuredPages
    ? new RegExp(`^${escapeRegExp(configuredPages)}/(.+)\\.vue$`, 'i')
    : sourceDirectory
      ? DEFAULT_SOURCE_PAGE
      : DEFAULT_PAGE;
  const match = pattern.exec(relativeTarget);
  if (!match) return undefined;
  const segments = match[1].split('/');
  const pagesDirectory = page.component.slice(0, page.component.length - match[1].length - '.vue'.length - 1);
  return { component: page.component, root, configFile, sourceDirectory, pagesDirectory, segments };
}

function configuredSourceDirectory(root: string, configFile: string | undefined): string | null | undefined {
  if (!configFile) return undefined;
  const name = nuxtConfigValue(configFile, (config, sourceFile) => {
    const value = propertyExpression(config, 'srcDir', sourceFile);
    if (value === undefined) return false;
    if (value === 'unknown' || !ts.isStringLiteralLike(value)) return undefined;
    return value.text;
  });
  if (name === false) return undefined;
  if (typeof name !== 'string') return null;
  const directory = path.resolve(root, name);
  const relative = path.relative(root, directory);
  return !path.isAbsolute(relative) && relative.split(path.sep)[0] !== '..' ? directory : null;
}

function configuredDirectoryOption(
  configFile: string | undefined,
  key: 'pages' | 'plugins' | 'layouts',
): string | null | undefined {
  if (!configFile) return undefined;
  const result = nuxtConfigValue(configFile, (config, sourceFile) => {
    const literal = envOverrideExpression(config, ['dir', key], sourceFile);
    if (literal === undefined) return false;
    if (literal === 'unknown' || !ts.isStringLiteralLike(literal)) return null;
    return normalizeRelativeSubdir(literal.text) ?? null;
  });
  if (result === false) return undefined;
  return result === undefined ? null : result;
}

function importedDefaultModule(name: string, sourceFile: SourceFile): string | undefined {
  for (const statement of sourceFile.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteralLike(statement.moduleSpecifier)) continue;
    const clause = statement.importClause;
    if (!clause || clause.isTypeOnly) continue;
    if (clause.name?.text === name) return statement.moduleSpecifier.text;
    const bindings = clause.namedBindings;
    if (
      bindings &&
      ts.isNamedImports(bindings) &&
      bindings.elements.some(
        (entry) => !entry.isTypeOnly && entry.name.text === name && entry.propertyName?.text === 'default',
      )
    )
      return statement.moduleSpecifier.text;
  }
  return undefined;
}

function configuredSeoModule(config: ObjectLiteralExpression, sourceFile: SourceFile): boolean {
  const modules = envOverrideExpression(config, ['modules'], sourceFile);
  if (!modules || modules === 'unknown' || !ts.isArrayLiteralExpression(modules)) return false;
  return modules.elements.some((entry) => {
    const value = unwrapExpression(entry);
    const name = ts.isArrayLiteralExpression(value) ? unwrapExpression(value.elements[0]) : value;
    if (!name) return false;
    if (ts.isStringLiteralLike(name)) return SEO_MODULES.has(name.text);
    const imported = ts.isIdentifier(name) ? importedDefaultModule(name.text, sourceFile) : undefined;
    return imported !== undefined && SEO_MODULES.has(imported);
  });
}

function configWritesTitle(configFile: string | undefined): boolean {
  return (
    nuxtConfigValue(configFile, (config, sourceFile) => {
      const app = envOverrideExpression(config, ['app'], sourceFile);
      // A mutated `app` object cannot be proven titleless, so do not report a missing title for it.
      if (app === 'unknown') return true;
      const head = app ? propertyValue(app, 'head') : undefined;
      return (head !== undefined && canWriteTitle(head)) || configuredSeoModule(config, sourceFile);
    }) === true
  );
}

function selectedLayout(sourceFile: SourceFile, checker: CheckerAdapter): string | undefined {
  for (const statement of sourceFile.statements) {
    if (!ts.isExpressionStatement(statement) || !ts.isCallExpression(statement.expression)) continue;
    const call = statement.expression;
    const options = unwrapExpression(call.arguments[0]);
    if (!options || !isNuxtGlobal(call.expression, checker, 'definePageMeta')) continue;
    const layout = propertyValue(options, 'layout');
    if (layout && ts.isStringLiteralLike(layout) && /^[\w-]+$/.test(layout.text)) return layout.text;
    if (layout?.kind === ts.SyntaxKind.FalseKeyword) return undefined;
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

function stripScriptExtension(filePath: string): string {
  const extension = path.extname(filePath).toLowerCase();
  return SCRIPT_EXTENSIONS.includes(extension) ? filePath.slice(0, -extension.length) : filePath;
}

function pluginRootsForSource(src: string, root: string, sourceRoots: readonly string[]): readonly string[] {
  return ROOT_ALIAS_PREFIX.test(src.trim()) ? [root] : sourceRoots;
}

function resolvePluginCandidates(src: string, root: string, sourceRoots: readonly string[]): string[] {
  const normalized = normalizeSlashes(src.trim())
    .replace(ALIAS_PREFIX, '')
    .replace(/^(?:\.\/)+/, '')
    .replace(/^\/+/, '');
  if (!normalized) return [];
  return pluginRootsForSource(src, root, sourceRoots).map((base) =>
    stripScriptExtension(path.resolve(base, normalized)),
  );
}

function resolvePluginFiles(src: string, root: string, sourceRoots: readonly string[]): string[] {
  const normalized = normalizeSlashes(src.trim())
    .replace(ALIAS_PREFIX, '')
    .replace(/^(?:\.\/)+/, '')
    .replace(/^\/+/, '');
  if (!normalized) return [];
  const hasExtension = SCRIPT_EXTENSIONS.includes(path.extname(normalized).toLowerCase());
  return pluginRootsForSource(src, root, sourceRoots).flatMap((base) => {
    const candidate = path.resolve(base, normalized);
    if (hasExtension) return [candidate];
    return SCRIPT_EXTENSIONS.map((extension) => `${candidate}${extension}`).filter((file) => fs.existsSync(file));
  });
}

function configuredPlugins(
  configFile: string | undefined,
  root: string,
  roots: readonly string[],
): { clientOnly: Set<string>; registered: string[] } {
  const clientOnly = new Set<string>();
  const nonClient = new Set<string>();
  const registered: string[] = [];
  nuxtConfigValue(configFile, (config, sourceFile) => {
    const plugins = propertyExpression(config, 'plugins', sourceFile);
    if (!plugins || plugins === 'unknown' || !ts.isArrayLiteralExpression(plugins)) return;
    for (const element of plugins.elements) {
      const value = unwrapExpression(element);
      if (!value) continue;
      if (ts.isStringLiteralLike(value)) {
        for (const resolved of resolvePluginCandidates(value.text, root, roots)) nonClient.add(resolved);
        registered.push(...resolvePluginFiles(value.text, root, roots));
        continue;
      }
      if (!ts.isObjectLiteralExpression(value)) continue;
      const srcNode = propertyValue(value, 'src');
      if (!srcNode || !ts.isStringLiteralLike(srcNode)) continue;
      const modeNode = propertyValue(value, 'mode');
      const isClient = modeNode && ts.isStringLiteralLike(modeNode) && modeNode.text === 'client';
      const target = isClient ? clientOnly : nonClient;
      for (const resolved of resolvePluginCandidates(srcNode.text, root, roots)) target.add(resolved);
      if (!isClient) registered.push(...resolvePluginFiles(srcNode.text, root, roots));
    }
  });
  for (const active of nonClient) clientOnly.delete(active);
  return { clientOnly, registered };
}

// Pages of one package that select the same layout share the answer, so a scan works it out once per program.
function setsHeadSiteWide(page: NuxtPage, layout: string | undefined, context: PerformanceRuleContext): boolean {
  const byProgram = memoizeForScan(
    siteWideHeadByScan,
    `${page.root}\0${layout ?? ''}`,
    () => new WeakMap<ProgramAdapter, boolean>(),
  );
  const known = byProgram.get(context.program);
  if (known !== undefined) return known;
  const answer = shellsSetHead(page, layout, context);
  byProgram.set(context.program, answer);
  return answer;
}

// The app shell and server/shared plugins apply globally. Layouts contribute only when the page selects them.
function shellsSetHead(
  { root, configFile, sourceDirectory }: NuxtPage,
  layout: string | undefined,
  context: PerformanceRuleContext,
): boolean {
  if (configWritesTitle(configFile)) return true;
  const configuredPluginsDir = configuredDirectoryOption(configFile, 'plugins');
  const configuredLayoutsDir = configuredDirectoryOption(configFile, 'layouts');
  if (configuredPluginsDir === null || (layout !== undefined && configuredLayoutsDir === null)) return true;
  const pluginsDir = configuredPluginsDir ?? 'plugins';
  const layoutsDir = configuredLayoutsDir ?? 'layouts';
  const roots = sourceDirectory ? [sourceDirectory] : [root, path.join(root, 'app')];
  const { clientOnly, registered } = configuredPlugins(configFile, root, roots);
  const pluginFiles = [
    ...roots.flatMap((directory) => folderFiles(path.join(directory, pluginsDir))),
    ...registered,
  ].filter((file) => !CLIENT_PLUGIN.test(file) && !clientOnly.has(stripScriptExtension(path.resolve(file))));
  const uniquePluginFiles = [...new Set(pluginFiles.map((file) => path.resolve(file)))];
  const files = [
    ...roots.flatMap((directory) => [
      path.join(directory, 'app.vue'),
      ...(layout ? [path.join(directory, layoutsDir, `${layout}.vue`)] : []),
    ]),
    ...(sourceDirectory ? [path.join(sourceDirectory, 'app', 'app.vue')] : []),
    ...uniquePluginFiles,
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
  let script;
  try {
    script = vue ? extractComponentScript(file, outcome.text) : { text: outcome.text, extension: '' };
  } catch {
    return true;
  }
  if (!script) return false;
  return withSyntax(bundled, () => {
    const parsed = bundled.createSourceFile(file + script.extension, script.text, bundled.ScriptTarget.Latest, true);
    return setsPageTitleSyntax(parsed);
  });
}

// `pages/shop.vue` renders `pages/shop/item.vue` inside its `<NuxtPage>`, so a title it sets covers the child.
function parentPageWritesHead({ pagesDirectory, segments }: NuxtPage, context: PerformanceRuleContext): boolean {
  return segments
    .slice(0, -1)
    .some((_, index) => writesHead(`${path.join(pagesDirectory, ...segments.slice(0, index + 1))}.vue`, context));
}

function isNonEmptyTitleValue(value: Expression | undefined, checker?: CheckerAdapter, template = false): boolean {
  const unwrapped = unwrapExpression(value);
  if (!unwrapped || ts.isVoidExpression(unwrapped) || unwrapped.kind === ts.SyntaxKind.NullKeyword) return false;
  if (checker && isUnshadowedGlobal(unwrapped, 'undefined', checker)) return false;
  if (!checker && ts.isIdentifier(unwrapped) && unwrapped.text === 'undefined') return false;
  if (ts.isStringLiteralLike(unwrapped)) {
    const text = template ? unwrapped.text.replaceAll(/%(?:s|separator)\b/gi, '') : unwrapped.text;
    if (text.trim() === '') return false;
  }
  return true;
}

function canWriteTitle(options: Expression | undefined, checker?: CheckerAdapter): boolean {
  const value = unwrapExpression(options);
  if (!value) return false;
  if (!ts.isObjectLiteralExpression(value)) return isNonEmptyTitleValue(value, checker);
  return value.properties.some((property) => {
    const name = property.name && staticPropertyName(property.name);
    if (name === undefined) return true;
    if (name !== 'title' && name !== 'titleTemplate') return false;
    return ts.isPropertyAssignment(property)
      ? isNonEmptyTitleValue(property.initializer, checker, name === 'titleTemplate')
      : true;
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
    // A head call inside any callback runs when that callback runs, not during setup, so it is not a page title.
    if (ts.isFunctionLike(node)) return false;
    if (ts.isIfStatement(node) && unwrapExpression(node.expression)?.kind === ts.SyntaxKind.FalseKeyword) {
      return Boolean(node.elseStatement && visit(node.elseStatement));
    }
    if (ts.isCallExpression(node)) {
      if (matchesHeadCall(node)) return true;
      const callee = unwrapExpression(node.expression);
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
  if (after < markup.length && /[A-Za-z0-9_]/.test(markup[after])) return -1;
  const end = markup.indexOf('>', after);
  return end === -1 ? -1 : end + 1;
}

function onlyHostsNestedPages(markup: string): boolean {
  if (!NUXT_PAGE_HOST.test(markup)) return false;
  const withoutHosts = stripMarkupRanges(markup, (start) => nuxtPageHostEnd(markup, start));
  return stripHtmlTags(withoutHosts).trim() === '';
}

function checkNuxtRouteMetadata(sourceFile: SourceFile, page: NuxtPage, context: PerformanceRuleContext) {
  const markup = componentMarkup(page.component);
  // A page that only hosts `<NuxtPage>` hands the route to its child pages.
  if (!markup?.trim() || onlyHostsNestedPages(markup) || TITLE_COMPONENT.test(markup) || rendersHeadComponent(markup))
    return;
  if (
    setsPageTitle(sourceFile, context.checker) ||
    parentPageWritesHead(page, context) ||
    setsHeadSiteWide(page, selectedLayout(sourceFile, context.checker), context)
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
  if (!call || !ts.isCallExpression(call) || !startsEmpty(call.arguments[0])) return undefined;
  const isRef = isVueImport(call.expression, checker, 'ref') || isNuxtGlobal(call.expression, checker, 'ref');
  const first = call.arguments[0] && unwrapExpression(call.arguments[0]);
  if (isRef && first && ts.isArrayLiteralExpression(first)) return 'array';
  if (
    isRef ||
    isVueImport(call.expression, checker, 'shallowRef') ||
    isNuxtGlobal(call.expression, checker, 'shallowRef')
  )
    return 'value';
  return undefined;
}

// Top-level `const items = ref([])` names of the page script.
function refNames(sourceFile: SourceFile, checker: CheckerAdapter) {
  const refs = new Map<string, 'value' | 'array'>();
  const symbols = new Map<string, SymbolAdapter>();
  for (const statement of sourceFile.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (!ts.isIdentifier(declaration.name) || isCredentialName(declaration.name.text)) continue;
      const kind = emptyRefKind(declaration.initializer, checker);
      const symbol = kind && checker.getSymbolAtLocation(declaration.name);
      if (kind && symbol) {
        refs.set(declaration.name.text, kind);
        symbols.set(declaration.name.text, symbol);
      }
    }
  }
  return { refs, symbols };
}

function onMountedBody(node: Node, checker: CheckerAdapter) {
  if (!ts.isCallExpression(node)) return undefined;
  if (!isVueImport(node.expression, checker, 'onMounted') && !isNuxtGlobal(node.expression, checker, 'onMounted'))
    return undefined;
  return hookCallbackBody(node, checker);
}

function checkNuxtClientFetch(sourceFile: SourceFile, page: NuxtPage, { checker, report }: PerformanceRuleContext) {
  const { refs: refKinds, symbols } = refNames(sourceFile, checker);
  const refs = new Set(refKinds.keys());
  // Report only when server rendering is known to be on: an unknown SSR setting cannot prove the content is
  // client-only, so it must not silence or produce this finding.
  if (!refs.size || configDisablesSsr({ configFile: page.configFile }) !== false) return;
  const markup = renderedComponentMarkup(page.component, 'vue');
  if (!markup) return;
  const route = leafPageRoute(page.pagesDirectory, page.segments, sourceFile, checker);
  if (route !== undefined && routeDisablesServerRendering(page.configFile, route, sourceFile, checker)) return;
  const refWrite = (node: Node) => {
    const write = componentWrite(node);
    if (!write) return undefined;
    const { target, value, append } = write;
    if (!ts.isPropertyAccessExpression(target) || target.name.text !== 'value') return undefined;
    const owner = unwrapExpression(target.expression);
    if (
      ts.isIdentifier(owner) &&
      refs.has(owner.text) &&
      symbols.get(owner.text) === checker.getSymbolAtLocation(owner) &&
      (!append || refKinds.get(owner.text) === 'array')
    )
      return { state: owner.text, value };
    return undefined;
  };
  const isFetch = (callee: Node) =>
    isUnshadowedGlobal(callee, 'fetch', checker) || isNuxtGlobal(callee, checker, '$fetch');
  excludeSetupPopulated(refs, sourceFile, refWrite);
  if (!refs.size) return;
  forEachClientFetch({
    sourceFile,
    mountBody: (call) => onMountedBody(call, checker),
    stateWrite: refWrite,
    isFetch,
    isRendered: (state) => markupReads(markup, 'vue', state),
    checker,
    visit: (found) => {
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
  if (!page || hasPrivateSegment(page.segments) || inPrivatePackage(page.component)) return;
  checkNuxtRouteMetadata(sourceFile, page, context);
  checkNuxtClientFetch(sourceFile, page, context);
}

// Another Nuxt rule may only know the project root, so it resolves the active config itself.
function nuxtSsrDisabled(root: string, segments?: readonly string[]): boolean {
  return configDisablesSsr({ configFile: nuxtConfigFile(root), segments }) === true;
}

export { checkNuxtPage, nuxtPage, nuxtSsrDisabled };
