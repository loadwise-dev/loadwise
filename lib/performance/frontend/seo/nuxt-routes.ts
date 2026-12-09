// Nuxt page rules, read from the script of a `pages/**/*.vue` (or `app/pages/**/*.vue` in Nuxt 4):
// - nuxt-missing-route-metadata: the page sets no title through `useHead`, `useSeoMeta` or the
//   `<Title>` component, and neither `app.vue`, a layout, a plugin nor `nuxt.config` sets one site-wide.
// - nuxt-client-fetched-page-content: the page fills a rendered ref from a fetch inside `onMounted`, which runs only
//   in the browser, so the server HTML that crawlers and link previews read lacks that content.
import fs from 'node:fs';
import path from 'node:path';
import * as bundled from 'typescript';
import { componentOfScript } from '../../../shared/analysis/component-scripts.js';
import { normalizeSlashes } from '../../../shared/system/posix-path.js';
import { ts, withSyntax } from '../../engine/compiler.js';
import { isUnshadowedGlobal, staticPropertyName, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter, SymbolAdapter } from '../../../shared/types.js';
import type { Expression, Node, ObjectLiteralExpression, SourceFile } from 'typescript';
import { importedName, isVueImport, walkAll } from '../frontend-helpers.js';
import { CLIENT_FETCH_REASON, componentWrite, contentFetch, isCredentialName } from './client-fetched-content.js';
import {
  componentMarkup,
  componentMarkupOutcome,
  excludeSetupPopulated,
  firstScriptStatement,
  hookCallbackBody,
  markupReads,
  packageDependsOn,
  packageRootOf,
  readTextOutcome,
  rendersHeadComponent,
  scriptComponent,
  startsEmpty,
} from './component-pages.js';
import { hasPrivateSegment, inPrivatePackage } from './next-routes.js';
import { CONFIG_EXTENSIONS, effectiveConfigProperty, nuxtConfigValue } from './nuxt-config.js';
import { isNuxtGlobal, NUXT_MODULES } from './nuxt-globals.js';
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
const TITLE_COMPONENT = /<(?:Title|Head)[\s>/]/;
// Modules that give every route a title from the site config.
const SEO_MODULES = new Set(['@nuxtjs/seo', 'nuxt-seo-utils', 'nuxt-seo-kit', '@nuxtjs/seo-kit']);
const CLIENT_PLUGIN = /\.client\.[cm]?[jt]sx?$/i;
const SCRIPT_EXTENSIONS = ['.ts', '.mts', '.cts', '.js', '.mjs', '.cjs'];
const ALIAS_PREFIX = /^(?:~~|@@|~|@)\//;
const sourcesByProgram = new WeakMap<ProgramAdapter, Map<string, SourceFile>>();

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
    .replaceAll(/^\/+|\/+$/g, '');
  if (!cleaned || cleaned.split('/').some((segment) => segment === '..')) return undefined;
  return cleaned;
}

function nuxtPage(sourceFile: SourceFile): NuxtPage | undefined {
  const page = scriptComponent(sourceFile, '.vue');
  if (!page) return undefined;
  const root = packageRootOf(page.component);
  if (!root || !packageDependsOn(page.component, 'nuxt')) return undefined;
  const configFile = CONFIG_EXTENSIONS.map((extension) => path.join(root, `nuxt.config.${extension}`)).find(
    fs.existsSync,
  );
  const sourceDirectory = configuredSourceDirectory(root, configFile);
  if (sourceDirectory === null) return undefined;
  const configuredPages = configuredDirectoryOption(configFile, 'pages');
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
  if (hasPrivateSegment(segments) || inPrivatePackage(page.component)) return undefined;
  const pagesDirectory = page.component.slice(0, page.component.length - match[1].length - '.vue'.length - 1);
  return { component: page.component, root, configFile, sourceDirectory, pagesDirectory, segments };
}

function pageRoutePath(segments: readonly string[]): string {
  const parts = segments.map((segment) => (segment.startsWith('[') ? '*' : segment));
  if (parts.at(-1) === 'index') parts.pop();
  return `/${parts.join('/')}`;
}

function routeRuleMatches(pattern: string, routePath: string): boolean {
  if (pattern === '/**' || pattern === '/*' || pattern === routePath) return true;
  if (pattern.endsWith('/**')) {
    const prefix = pattern.slice(0, -3);
    return routePath === prefix || routePath.startsWith(`${prefix}/`);
  }
  return false;
}

function configuredSourceDirectory(root: string, configFile: string | undefined): string | null | undefined {
  if (!configFile) return undefined;
  const name = nuxtConfigValue(configFile, (config) => {
    const option = effectiveConfigProperty(config, 'srcDir');
    if (!option) return false;
    if (option === 'unknown' || !ts.isPropertyAssignment(option)) return undefined;
    const value = unwrapExpression(option.initializer);
    if (ts.isStringLiteralLike(value)) return value.text;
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
): string | undefined {
  return nuxtConfigValue(configFile, (config) => {
    const dirProperty = effectiveConfigProperty(config, 'dir');
    if (!dirProperty || dirProperty === 'unknown' || !ts.isPropertyAssignment(dirProperty)) return undefined;
    const dirValue = unwrapExpression(dirProperty.initializer);
    if (!dirValue || !ts.isObjectLiteralExpression(dirValue)) return undefined;
    const target = effectiveConfigProperty(dirValue, key);
    if (!target || target === 'unknown' || !ts.isPropertyAssignment(target)) return undefined;
    const literal = unwrapExpression(target.initializer);
    return literal && ts.isStringLiteralLike(literal) ? normalizeRelativeSubdir(literal.text) : undefined;
  });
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
  const property = effectiveConfigProperty(config, 'modules');
  if (!property || property === 'unknown' || !ts.isPropertyAssignment(property)) return false;
  const modules = unwrapExpression(property.initializer);
  if (!ts.isArrayLiteralExpression(modules)) return false;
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
      const app = propertyValue(config, 'app');
      const head = app && propertyValue(app, 'head');
      return (head !== undefined && canWriteTitle(head)) || configuredSeoModule(config, sourceFile);
    }) === true
  );
}

function configDisablesSsr(page: NuxtPage): boolean {
  return (
    nuxtConfigValue(page.configFile, (config) => {
      const option = effectiveConfigProperty(config, 'ssr');
      if (
        option !== undefined &&
        option !== 'unknown' &&
        ts.isPropertyAssignment(option) &&
        unwrapExpression(option.initializer).kind === ts.SyntaxKind.FalseKeyword
      ) {
        return true;
      }
      const rulesProperty = effectiveConfigProperty(config, 'routeRules');
      if (!rulesProperty || rulesProperty === 'unknown' || !ts.isPropertyAssignment(rulesProperty)) return false;
      const routeRules = unwrapExpression(rulesProperty.initializer);
      if (!routeRules || !ts.isObjectLiteralExpression(routeRules)) return false;
      const routePath = pageRoutePath(page.segments);
      return routeRules.properties.some((property) => {
        if (!ts.isPropertyAssignment(property)) return false;
        const key = staticPropertyName(property.name);
        if (!key || !routeRuleMatches(key, routePath)) return false;
        const ruleConfig = unwrapExpression(property.initializer);
        return ruleConfig && propertyValue(ruleConfig, 'ssr')?.kind === ts.SyntaxKind.FalseKeyword;
      });
    }) === true
  );
}

function couldContainChildPages(directory: string): boolean {
  try {
    return fs
      .readdirSync(directory, { withFileTypes: true })
      .some((entry) => entry.isDirectory() || entry.isSymbolicLink() || /\.(?:vue|[cm]?[jt]sx?)$/i.test(entry.name));
  } catch (error) {
    return !(error instanceof Error && 'code' in error && (error.code === 'ENOENT' || error.code === 'ENOTDIR'));
  }
}

function leafPageRoute(page: NuxtPage, sourceFile: SourceFile, checker: CheckerAdapter): string | undefined {
  // A route parent can render on child pages. The index file itself fills the default child route.
  const leaf = page.segments.at(-1);
  if (leaf !== 'index' && couldContainChildPages(path.join(page.pagesDirectory, ...page.segments))) return;
  if (!leaf || /\.(?:client|server)$/.test(leaf) || !/^[\w.-]+$/.test(leaf)) return;
  const folders = page.segments.slice(0, -1).filter((segment) => !/^\([\w-]+\)$/.test(segment));
  if (folders.some((segment) => !/^[\w.-]+$/.test(segment))) return;
  for (const statement of sourceFile.statements) {
    if (!ts.isExpressionStatement(statement) || !ts.isCallExpression(statement.expression)) continue;
    const call = statement.expression;
    if (isNuxtGlobal(call.expression, checker, 'defineRouteRules')) return;
    if (!isNuxtGlobal(call.expression, checker, 'definePageMeta')) continue;
    const options = unwrapExpression(call.arguments[0]);
    if (!options || !ts.isObjectLiteralExpression(options)) return;
    if (['alias', 'path'].some((key) => effectiveProperty(options, key, { guardSpreadGetters: true }) !== undefined))
      return;
  }
  return '/' + (leaf === 'index' ? folders : [...folders, leaf]).join('/');
}

function staticConfigValue(object: ObjectLiteralExpression, key: string): Expression | undefined {
  const property = effectiveProperty(object, key, { guardSpreadGetters: true });
  if (property && property !== 'unknown' && ts.isPropertyAssignment(property))
    return unwrapExpression(property.initializer);
}

function configMayOverrideRouteRendering(config: ObjectLiteralExpression): boolean {
  const overrides = ['extends', 'extensions', 'hooks', 'nitro', 'router'];
  if (overrides.some((key) => effectiveProperty(config, key, { guardSpreadGetters: true }) !== undefined)) return true;
  if (config.properties.some((property) => staticPropertyName(property.name)?.startsWith('$'))) return true;
  const modules = effectiveProperty(config, 'modules', { guardSpreadGetters: true });
  if (!modules) return false;
  const list =
    modules !== 'unknown' && ts.isPropertyAssignment(modules) ? unwrapExpression(modules.initializer) : undefined;
  return list === undefined || !ts.isArrayLiteralExpression(list) || list.elements.length > 0;
}

function routeDisablesServerRendering(configFile: string | undefined, route: string): boolean {
  return (
    nuxtConfigValue(configFile, (config) => {
      if (configMayOverrideRouteRendering(config)) return false;
      const rules = staticConfigValue(config, 'routeRules');
      const rule = rules && ts.isObjectLiteralExpression(rules) ? staticConfigValue(rules, route) : undefined;
      return (
        rule !== undefined &&
        ts.isObjectLiteralExpression(rule) &&
        staticConfigValue(rule, 'ssr')?.kind === ts.SyntaxKind.FalseKeyword
      );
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

function resolvePluginCandidates(src: string, roots: readonly string[]): string[] {
  const normalized = normalizeSlashes(src.trim())
    .replace(ALIAS_PREFIX, '')
    .replace(/^(?:\.\/)+/, '')
    .replace(/^\/+/, '');
  if (!normalized) return [];
  return roots.map((root) => stripScriptExtension(path.resolve(root, normalized)));
}

function resolvePluginFiles(src: string, roots: readonly string[]): string[] {
  const normalized = normalizeSlashes(src.trim())
    .replace(ALIAS_PREFIX, '')
    .replace(/^(?:\.\/)+/, '')
    .replace(/^\/+/, '');
  if (!normalized) return [];
  const hasExtension = SCRIPT_EXTENSIONS.includes(path.extname(normalized).toLowerCase());
  return roots.flatMap((root) => {
    const candidate = path.resolve(root, normalized);
    if (hasExtension) return [candidate];
    return SCRIPT_EXTENSIONS.map((extension) => `${candidate}${extension}`).filter((file) => fs.existsSync(file));
  });
}

function configuredPlugins(
  configFile: string | undefined,
  roots: readonly string[],
): { clientOnly: Set<string>; registered: string[] } {
  const clientOnly = new Set<string>();
  const nonClient = new Set<string>();
  const registered: string[] = [];
  nuxtConfigValue(configFile, (config) => {
    const property = effectiveConfigProperty(config, 'plugins');
    if (!property || property === 'unknown' || !ts.isPropertyAssignment(property)) return;
    const plugins = unwrapExpression(property.initializer);
    if (!ts.isArrayLiteralExpression(plugins)) return;
    for (const element of plugins.elements) {
      const value = unwrapExpression(element);
      if (!value) continue;
      if (ts.isStringLiteralLike(value)) {
        for (const resolved of resolvePluginCandidates(value.text, roots)) nonClient.add(resolved);
        registered.push(...resolvePluginFiles(value.text, roots));
        continue;
      }
      if (!ts.isObjectLiteralExpression(value)) continue;
      const srcNode = propertyValue(value, 'src');
      if (!srcNode || !ts.isStringLiteralLike(srcNode)) continue;
      const modeNode = propertyValue(value, 'mode');
      const isClient = modeNode && ts.isStringLiteralLike(modeNode) && modeNode.text === 'client';
      const target = isClient ? clientOnly : nonClient;
      for (const resolved of resolvePluginCandidates(srcNode.text, roots)) target.add(resolved);
      if (!isClient) registered.push(...resolvePluginFiles(srcNode.text, roots));
    }
  });
  for (const active of nonClient) clientOnly.delete(active);
  return { clientOnly, registered };
}

// The app shell and server/shared plugins apply globally. Layouts contribute only when the page selects them.
function setsHeadSiteWide(
  { root, configFile, sourceDirectory }: NuxtPage,
  layout: string | undefined,
  context: PerformanceRuleContext,
): boolean {
  if (configWritesTitle(configFile)) return true;
  const roots = sourceDirectory ? [sourceDirectory] : [root, path.join(root, 'app')];
  const pluginsDir = configuredDirectoryOption(configFile, 'plugins') ?? 'plugins';
  const layoutsDir = configuredDirectoryOption(configFile, 'layouts') ?? 'layouts';
  const { clientOnly, registered } = configuredPlugins(configFile, roots);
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

function canWriteTitle(options: Expression | undefined, checker?: CheckerAdapter): boolean {
  const value = unwrapExpression(options);
  if (!value) return false;
  if (!ts.isObjectLiteralExpression(value)) return isNonEmptyTitleValue(value, checker);
  return value.properties.some((property) => {
    const name = property.name && staticPropertyName(property.name);
    if (name === undefined) return true;
    if (name !== 'title' && name !== 'titleTemplate') return false;
    return ts.isPropertyAssignment(property) ? isNonEmptyTitleValue(property.initializer, checker) : true;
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
    if (ts.isFunctionDeclaration(node)) return false;
    if ((ts.isArrowFunction(node) || ts.isFunctionExpression(node)) && ts.isVariableDeclaration(node.parent)) {
      return false;
    }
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

function checkNuxtRouteMetadata(sourceFile: SourceFile, page: NuxtPage, context: PerformanceRuleContext) {
  const markup = componentMarkup(page.component);
  // A page that only hosts `<NuxtPage>` hands the route to its child pages.
  if (!markup?.trim() || /<NuxtPage[\s>/]/.test(markup) || TITLE_COMPONENT.test(markup) || rendersHeadComponent(markup))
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
  if (!ts.isCallExpression(node)) return undefined;
  if (!isVueImport(node.expression, checker, 'onMounted') && !isNuxtGlobal(node.expression, checker, 'onMounted'))
    return undefined;
  return hookCallbackBody(node);
}

function checkNuxtClientFetch(sourceFile: SourceFile, page: NuxtPage, { checker, report }: PerformanceRuleContext) {
  const { refs: refKinds, symbols } = refNames(sourceFile, checker);
  const refs = new Set(refKinds.keys());
  if (!refs.size || configDisablesSsr(page)) return;
  const markup = componentMarkup(page.component);
  if (!markup) return;
  const route = leafPageRoute(page, sourceFile, checker);
  if (route !== undefined && routeDisablesServerRendering(page.configFile, route)) return;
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
  walkAll(sourceFile, (node) => {
    const body = onMountedBody(node, checker);
    const found = body && contentFetch(body, refWrite, isFetch, checker);
    if (!found || ![...found.filledStates].some((state) => markupReads(markup, 'vue', state))) return;
    report(
      found.fetchCall,
      'nuxt-client-fetched-page-content',
      'This Nuxt page fetches the content it renders inside `onMounted`, which runs only in the browser, so the server HTML that crawlers and link previews read has none of it. Load it with `useFetch` or `useAsyncData` in the page setup instead, which fetch on the server and hand the data to the client.',
      CLIENT_FETCH_REASON,
    );
  });
}

function checkNuxtPage(sourceFile: SourceFile, context: PerformanceRuleContext): void {
  const page = nuxtPage(sourceFile);
  if (!page) return;
  checkNuxtRouteMetadata(sourceFile, page, context);
  checkNuxtClientFetch(sourceFile, page, context);
}

export { checkNuxtPage };
