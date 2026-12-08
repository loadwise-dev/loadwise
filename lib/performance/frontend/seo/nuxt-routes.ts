// Nuxt page rules, read from the script of a `pages/**/*.vue` (or `app/pages/**/*.vue` in Nuxt 4):
// - nuxt-missing-route-metadata: the page sets no title through `useHead`, `useSeoMeta`, `definePageMeta` or the
//   `<Title>` component, and neither `app.vue`, a layout, a plugin nor `nuxt.config` sets one site-wide.
// - nuxt-client-fetched-page-content: the page fills a rendered ref from a fetch inside `onMounted`, which runs only
//   in the browser, so the server HTML that crawlers and link previews read lacks that content.
import fs from 'node:fs';
import path from 'node:path';
import { ts } from '../../engine/compiler.js';
import { isUnshadowedGlobal, staticPropertyName, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, PerformanceRuleContext } from '../../../shared/types.js';
import type { Expression, Node, SourceFile } from 'typescript';
import { importedName, isVueImport, walkAll } from '../frontend-helpers.js';
import { CLIENT_FETCH_REASON, contentFetch, isCredentialName } from './client-fetched-content.js';
import {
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
} from './component-pages.js';
import { hasPrivateSegment, inPrivatePackage } from './next-routes.js';
import { isNuxtGlobal, NUXT_MODULES } from './nuxt-globals.js';

const PAGE = /^(?:app\/)?pages\/(.+)\.vue$/i;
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
const SEO_MODULE = /['"](?:@nuxtjs\/seo|nuxt-seo-utils|nuxt-seo-kit|@nuxtjs\/seo-kit)['"]/;
const CONFIG_TITLE = /\btitle(?:Template)?\s*:/;
const SSR_DISABLED = /\bssr\s*:\s*false\b/;
const CONFIG_NAMES = ['nuxt.config.ts', 'nuxt.config.js', 'nuxt.config.mjs', 'nuxt.config.mts'];
// Files that wrap every page: the root component, layouts and plugins, in a Nuxt 3 or Nuxt 4 (`app/`) layout.
const SITE_WIDE_FILES = ['app.vue', 'app/app.vue'];
const SITE_WIDE_FOLDERS = ['layouts', 'app/layouts', 'plugins', 'app/plugins'];

interface NuxtPage {
  component: string;
  root: string;
  // The `pages` directory and the page's path segments under it.
  pagesDirectory: string;
  segments: string[];
}

function nuxtPage(sourceFile: SourceFile): NuxtPage | undefined {
  const page = scriptComponent(sourceFile, '.vue');
  const match = page && PAGE.exec(page.scoped);
  if (!page || !match) return undefined;
  const segments = match[1].split('/');
  if (hasPrivateSegment(segments) || inPrivatePackage(page.component)) return undefined;
  const root = packageRootOf(page.component);
  if (!root || !packageDependsOn(page.component, 'nuxt')) return undefined;
  const pagesDirectory = page.component.slice(0, page.component.length - match[1].length - '.vue'.length - 1);
  return { component: page.component, root, pagesDirectory, segments };
}

function nuxtConfigText(root: string): string {
  return CONFIG_NAMES.map((name) => readText(path.join(root, name)) ?? '').join('\n');
}

function folderFiles(folder: string): string[] {
  try {
    return fs.readdirSync(folder).map((name) => path.join(folder, name));
  } catch {
    return [];
  }
}

// A component, layout or plugin that writes the head for every page.
function setsHeadSiteWide(root: string): boolean {
  const config = nuxtConfigText(root);
  if (CONFIG_TITLE.test(config) || SEO_MODULE.test(config)) return true;
  const files = [
    ...SITE_WIDE_FILES.map((name) => path.join(root, name)),
    ...SITE_WIDE_FOLDERS.flatMap((folder) => folderFiles(path.join(root, folder))),
  ];
  return files.some(writesHead);
}

function writesHead(file: string): boolean {
  const text = readText(file);
  return text !== undefined && (HEAD_CALL.test(text) || TITLE_COMPONENT.test(text));
}

// `pages/shop.vue` renders `pages/shop/item.vue` inside its `<NuxtPage>`, so a title it sets covers the child.
function parentPageWritesHead({ pagesDirectory, segments }: NuxtPage): boolean {
  return segments
    .slice(0, -1)
    .some((_, index) => writesHead(`${path.join(pagesDirectory, ...segments.slice(0, index + 1))}.vue`));
}

function calledName(node: Node): string | undefined {
  if (!ts.isCallExpression(node)) return;
  const callee = unwrapExpression(node.expression);
  return ts.isIdentifier(callee) ? callee.text : undefined;
}

// `definePageMeta({ title })` feeds a layout that reads `route.meta.title`.
function setsPageTitle(sourceFile: SourceFile, checker: CheckerAdapter): boolean {
  let found = false;
  walkAll(sourceFile, (node) => {
    const name = !found && calledName(node);
    if (!name || !ts.isCallExpression(node)) return;
    if (HEAD_CALLS.has(name) || HEAD_CALLS.has(importedName(node.expression, checker, NUXT_MODULES) ?? '')) {
      found = true;
      return;
    }
    const meta = name === 'definePageMeta' ? unwrapExpression(node.arguments[0]) : undefined;
    if (meta && ts.isObjectLiteralExpression(meta))
      found = meta.properties.some((property) => !property.name || staticPropertyName(property.name) === 'title');
  });
  return found;
}

function checkNuxtRouteMetadata(sourceFile: SourceFile, page: NuxtPage, { checker, report }: PerformanceRuleContext) {
  const markup = componentMarkup(page.component);
  // A page that only hosts `<NuxtPage>` hands the route to its child pages.
  if (!markup?.trim() || /<NuxtPage[\s>/]/.test(markup) || TITLE_COMPONENT.test(markup) || rendersHeadComponent(markup))
    return;
  if (setsPageTitle(sourceFile, checker) || parentPageWritesHead(page) || setsHeadSiteWide(page.root)) return;
  const node = firstScriptStatement(sourceFile);
  if (node)
    report(
      node,
      'nuxt-missing-route-metadata',
      "This Nuxt page sets no title, and neither `app.vue`, a layout, a plugin nor `nuxt.config` sets one for every page, so the route is served without a <title> and search results fall back to text the search engine picks. Call `useSeoMeta({ title: '…', description: '…' })` here, or set `app.head.titleTemplate` in `nuxt.config`.",
    );
}

// `ref(...)` or `shallowRef(...)` from Vue, imported or auto-imported, that starts without content, such as `ref([])`;
// `ref(await $fetch(url))` already renders its content on the server.
function isEmptyRefCall(expression: Expression | undefined, checker: CheckerAdapter): boolean {
  const call = unwrapExpression(expression);
  if (!call || !ts.isCallExpression(call) || !startsEmpty(call.arguments[0])) return false;
  return ['ref', 'shallowRef'].some(
    (name) => isVueImport(call.expression, checker, name) || isNuxtGlobal(call.expression, checker, name),
  );
}

// Top-level `const items = ref([])` names of the page script.
function refNames(sourceFile: SourceFile, checker: CheckerAdapter): Set<string> {
  const names = new Set<string>();
  for (const statement of sourceFile.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations)
      if (
        ts.isIdentifier(declaration.name) &&
        !isCredentialName(declaration.name.text) &&
        isEmptyRefCall(declaration.initializer, checker)
      )
        names.add(declaration.name.text);
  }
  return names;
}

function onMountedBody(node: Node, checker: CheckerAdapter) {
  if (!ts.isCallExpression(node)) return;
  if (!isVueImport(node.expression, checker, 'onMounted') && !isNuxtGlobal(node.expression, checker, 'onMounted'))
    return;
  return hookCallbackBody(node);
}

function checkNuxtClientFetch(sourceFile: SourceFile, page: NuxtPage, { checker, report }: PerformanceRuleContext) {
  const refs = refNames(sourceFile, checker);
  if (!refs.size || SSR_DISABLED.test(nuxtConfigText(page.root))) return;
  const markup = componentMarkup(page.component);
  if (!markup) return;
  // `items.value = ...` on a top-level ref.
  const refWrite = (node: Node) => {
    if (!ts.isBinaryExpression(node) || node.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
    const target = unwrapExpression(node.left);
    if (!ts.isPropertyAccessExpression(target) || target.name.text !== 'value') return;
    const owner = unwrapExpression(target.expression);
    return ts.isIdentifier(owner) && refs.has(owner.text) ? { state: owner.text, value: node.right } : undefined;
  };
  const isFetch = (callee: Node) =>
    isUnshadowedGlobal(callee, 'fetch', checker) || isNuxtGlobal(callee, checker, '$fetch');
  walkAll(sourceFile, (node) => {
    const body = onMountedBody(node, checker);
    const found = body && contentFetch(body, refWrite, isFetch);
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
