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
import {
  effectiveProperty,
  isUnshadowedGlobal,
  staticPropertyName,
  unwrapExpression,
} from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../../shared/types.js';
import type { Expression, Node, ObjectLiteralExpression, SourceFile } from 'typescript';
import { importedName, isVueImport, walkAll } from '../frontend-helpers.js';
import { CLIENT_FETCH_REASON, componentWrite, contentFetch, isCredentialName } from './client-fetched-content.js';
import {
  componentMarkup,
  excludeSetupPopulated,
  firstScriptStatement,
  hookCallbackBody,
  markupReads,
  packageDependsOn,
  packageRootOf,
  readText,
  rendersHeadComponent,
  scriptComponent,
  startsEmpty,
} from './component-pages.js';
import { hasPrivateSegment, inPrivatePackage } from './next-routes.js';
import { isNuxtGlobal, NUXT_MODULES } from './nuxt-globals.js';
import { configObject } from './nuxt-sitewide-noindex.js';
import { propertyValue } from './sitewide-noindex.js';

const PAGE = /^(?:app\/)?pages\/(.+)\.vue$/i;
const SOURCE_PAGE = /^pages\/(.+)\.vue$/i;
const PAGES_DIRECTORY = /(?:^|\/)pages\//i;
const HEAD_CALL = /\buse(?:Server)?(?:Head|SeoMeta)(?:Safe)?\s*\(|\buseContentHead\s*\(/;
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
const CLIENT_PLUGIN = /\.client\.[cm]?[jt]sx?$/i;
const sourcesByProgram = new WeakMap<ProgramAdapter, Map<string, SourceFile>>();

interface NuxtPage {
  component: string;
  root: string;
  sourceDirectory?: string;
  // The `pages` directory and the page's path segments under it.
  pagesDirectory: string;
  segments: string[];
}

function nuxtPage(sourceFile: SourceFile): NuxtPage | undefined {
  const page = scriptComponent(sourceFile, '.vue');
  if (!page || !PAGES_DIRECTORY.test(page.scoped)) return undefined;
  const root = packageRootOf(page.component);
  if (!root || !packageDependsOn(page.component, 'nuxt')) return undefined;
  const sourceDirectory = configuredSourceDirectory(root);
  const match = sourceDirectory
    ? SOURCE_PAGE.exec(normalizeSlashes(path.relative(sourceDirectory, page.component)))
    : PAGE.exec(page.scoped);
  if (!match) return undefined;
  const segments = match[1].split('/');
  if (hasPrivateSegment(segments) || inPrivatePackage(page.component)) return undefined;
  const pagesDirectory = page.component.slice(0, page.component.length - match[1].length - '.vue'.length - 1);
  return { component: page.component, root, sourceDirectory, pagesDirectory, segments };
}

function folderFiles(folder: string): string[] {
  try {
    return fs.readdirSync(folder).map((name) => path.join(folder, name));
  } catch {
    return [];
  }
}

function findNuxtConfigValue<Result>(
  root: string,
  read: (config: ObjectLiteralExpression) => Result | undefined,
): Result | undefined {
  for (const name of CONFIG_NAMES) {
    const file = path.join(root, name);
    const text = readText(file);
    if (!text) continue;
    const value = withSyntax(bundled, () => {
      const config = configObject(bundled.createSourceFile(file, text, bundled.ScriptTarget.Latest, true));
      return config && read(config);
    });
    if (value !== undefined) return value;
  }
}

function someNuxtConfig(root: string, matches: (config: ObjectLiteralExpression) => boolean): boolean {
  return findNuxtConfigValue(root, (config) => (matches(config) ? true : undefined)) === true;
}

function configuredSourceDirectory(root: string): string | undefined {
  const name = findNuxtConfigValue(root, (config) => {
    const option = effectiveProperty(config, 'srcDir', { guardSpreadGetters: true });
    if (!option || option === 'unknown' || !ts.isPropertyAssignment(option)) return;
    const value = unwrapExpression(option.initializer);
    if (ts.isStringLiteralLike(value)) return value.text;
  });
  if (name === undefined) return;
  const directory = path.resolve(root, name);
  const relative = path.relative(root, directory);
  if (!path.isAbsolute(relative) && relative.split(path.sep)[0] !== '..') return directory;
}

function configuredSeoModule(config: ObjectLiteralExpression): boolean {
  const property = effectiveProperty(config, 'modules', { guardSpreadGetters: true });
  if (!property || property === 'unknown' || !ts.isPropertyAssignment(property)) return false;
  const modules = unwrapExpression(property.initializer);
  if (!ts.isArrayLiteralExpression(modules)) return false;
  return modules.elements.some((entry) => {
    const value = unwrapExpression(entry);
    const name = ts.isArrayLiteralExpression(value) ? unwrapExpression(value.elements[0]) : value;
    return name !== undefined && ts.isStringLiteralLike(name) && SEO_MODULES.has(name.text);
  });
}

function configWritesTitle(root: string): boolean {
  return someNuxtConfig(root, (config) => {
    const app = propertyValue(config, 'app');
    const head = app && propertyValue(app, 'head');
    return (head !== undefined && canWriteTitle(head)) || configuredSeoModule(config);
  });
}

function configDisablesServerRendering(root: string): boolean {
  return someNuxtConfig(root, (config) => {
    const option = effectiveProperty(config, 'ssr', { guardSpreadGetters: true });
    return (
      option !== undefined &&
      option !== 'unknown' &&
      ts.isPropertyAssignment(option) &&
      unwrapExpression(option.initializer).kind === ts.SyntaxKind.FalseKeyword
    );
  });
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

function routeDisablesServerRendering(root: string, route: string): boolean {
  return someNuxtConfig(root, (config) => {
    if (configMayOverrideRouteRendering(config)) return false;
    const rules = staticConfigValue(config, 'routeRules');
    const rule = rules && ts.isObjectLiteralExpression(rules) ? staticConfigValue(rules, route) : undefined;
    return (
      rule !== undefined &&
      ts.isObjectLiteralExpression(rule) &&
      staticConfigValue(rule, 'ssr')?.kind === ts.SyntaxKind.FalseKeyword
    );
  });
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

// The app shell and plugins apply globally. Layouts contribute only when the page selects them.
function setsHeadSiteWide(
  { root, sourceDirectory }: NuxtPage,
  layout: string | undefined,
  context: PerformanceRuleContext,
): boolean {
  if (configWritesTitle(root)) return true;
  const roots = sourceDirectory ? [sourceDirectory] : [root, path.join(root, 'app')];
  const files = roots.flatMap((directory) => [
    path.join(directory, 'app.vue'),
    ...folderFiles(path.join(directory, 'plugins')).filter((file) => !CLIENT_PLUGIN.test(file)),
    ...(layout ? [path.join(directory, 'layouts', `${layout}.vue`)] : []),
  ]);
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
  if (vue && TITLE_COMPONENT.test(componentMarkup(file) ?? '')) return true;
  const source = programSource(file, program);
  if (source) return setsPageTitle(source, checker);
  // A targeted scan may omit the shell's script. Preserve the existing conservative fallback.
  return HEAD_CALL.test(readText(file) ?? '');
}

// `pages/shop.vue` renders `pages/shop/item.vue` inside its `<NuxtPage>`, so a title it sets covers the child.
function parentPageWritesHead({ pagesDirectory, segments }: NuxtPage, context: PerformanceRuleContext): boolean {
  return segments
    .slice(0, -1)
    .some((_, index) => writesHead(`${path.join(pagesDirectory, ...segments.slice(0, index + 1))}.vue`, context));
}

function canWriteTitle(options: Expression | undefined): boolean {
  const value = unwrapExpression(options);
  if (!value) return false;
  if (!ts.isObjectLiteralExpression(value)) return true;
  return value.properties.some((property) => {
    const name = property.name && staticPropertyName(property.name);
    return name === undefined || name === 'title' || name === 'titleTemplate';
  });
}

// `definePageMeta({ title })` is route data. It only affects the document once a shell renders it.
function setsPageTitle(sourceFile: SourceFile, checker: CheckerAdapter): boolean {
  let found = false;
  walkAll(sourceFile, (node) => {
    if (found || !ts.isCallExpression(node)) return;
    const callee = unwrapExpression(node.expression);
    if (!ts.isIdentifier(callee)) return;
    const name = callee.text;
    const headCall = importedName(node.expression, checker, NUXT_MODULES) ?? name;
    if (HEAD_CALLS.has(headCall) && isNuxtGlobal(node.expression, checker, headCall))
      found = headCall === 'useContentHead' || canWriteTitle(node.arguments[0]);
  });
  return found;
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
  for (const statement of sourceFile.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (!ts.isIdentifier(declaration.name) || isCredentialName(declaration.name.text)) continue;
      const kind = emptyRefKind(declaration.initializer, checker);
      if (kind) refs.set(declaration.name.text, kind);
    }
  }
  return refs;
}

function onMountedBody(node: Node, checker: CheckerAdapter) {
  if (!ts.isCallExpression(node)) return;
  if (!isVueImport(node.expression, checker, 'onMounted') && !isNuxtGlobal(node.expression, checker, 'onMounted'))
    return;
  return hookCallbackBody(node);
}

function checkNuxtClientFetch(sourceFile: SourceFile, page: NuxtPage, { checker, report }: PerformanceRuleContext) {
  const refKinds = refNames(sourceFile, checker);
  const refs = new Set(refKinds.keys());
  if (!refs.size || configDisablesServerRendering(page.root)) return;
  const markup = componentMarkup(page.component);
  if (!markup) return;
  const route = leafPageRoute(page, sourceFile, checker);
  if (route !== undefined && routeDisablesServerRendering(page.root, route)) return;
  const refWrite = (node: Node) => {
    const write = componentWrite(node);
    if (!write) return;
    const { target, value, append } = write;
    if (!ts.isPropertyAccessExpression(target) || target.name.text !== 'value') return;
    const owner = unwrapExpression(target.expression);
    if (ts.isIdentifier(owner) && refs.has(owner.text) && (!append || refKinds.get(owner.text) === 'array'))
      return { state: owner.text, value };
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
