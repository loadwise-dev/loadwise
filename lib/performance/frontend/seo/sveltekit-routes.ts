// SvelteKit page rules, read from the script of a `src/routes/**/+page.svelte`:
// - svelte-missing-route-metadata: neither the page nor any `+layout.svelte` above it writes a <title> in
//   `<svelte:head>`, so the route is served without one.
// - svelte-client-fetched-page-content: the page fills rendered state from a `fetch` inside `onMount`, which runs
//   only in the browser, so the server HTML that crawlers and link previews read lacks that content.
import fs from 'node:fs';
import path from 'node:path';
import * as bundled from 'typescript';
import { ts } from '../../engine/compiler.js';
import { isUnshadowedGlobal, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, PerformanceRuleContext } from '../../../shared/types.js';
import type { Expression, Node, SourceFile } from 'typescript';
import { importedName, walkAll } from '../frontend-helpers.js';
import { CLIENT_FETCH_REASON, contentFetch, isCredentialName } from './client-fetched-content.js';
import {
  componentMarkup,
  excludeSetupPopulated,
  firstScriptStatement,
  hookCallbackBody,
  markupReads,
  packageDependsOn,
  readText,
  renderedComponentMarkup,
  rendersHeadComponent,
  scriptComponent,
  startsEmpty,
} from './component-pages.js';
import { hasPrivateSegment, inPrivatePackage } from './next-routes.js';

const PAGE = /^(src\/routes)\/(?:(.*)\/)?\+page\.svelte$/i;
const HEAD_TAGS = /<(\/?svelte:head|title)(?=[\s/>])/gi;
const SCRIPT_EXTENSIONS = ['ts', 'js'];
const SVELTE_MODULES = ['svelte'];
const TEMPLATE_TITLE = /<title\b[^>]*>\s*[^<\s]/i;

interface SvelteKitPage {
  component: string;
  directory: string;
  routesDirectory: string;
}

function svelteKitPage(sourceFile: SourceFile): SvelteKitPage | undefined {
  const page = scriptComponent(sourceFile, '.svelte');
  const match = page && PAGE.exec(page.scoped);
  if (!page || !match) return undefined;
  const segments = (match[2] ?? '').split('/').filter(Boolean);
  if (hasPrivateSegment(segments) || inPrivatePackage(page.component)) return undefined;
  if (!packageDependsOn(page.component, '@sveltejs/kit')) return undefined;
  const directory = path.dirname(page.component);
  const routesDirectory = path.join(page.component.slice(0, page.component.length - page.scoped.length), match[1]);
  return { component: page.component, directory, routesDirectory };
}

// The page's directory and each one above it, up to the routes directory.
function routeDirectories({ directory, routesDirectory }: SvelteKitPage): string[] {
  const directories = [directory];
  for (let current = directory; path.resolve(current) !== path.resolve(routesDirectory);) {
    const parent = path.dirname(current);
    if (parent === current) break;
    directories.push(parent);
    current = parent;
  }
  return directories;
}

function writesTitle(markup: string | undefined): boolean {
  if (markup === undefined) return false;
  let insideHead = false;
  let hasTitle = false;
  for (const [, tag] of markup.matchAll(HEAD_TAGS)) {
    switch (tag.toLowerCase()) {
      case 'svelte:head':
        insideHead = true;
        hasTitle = false;
        break;
      case 'title':
        hasTitle ||= insideHead;
        break;
      case '/svelte:head':
        if (hasTitle) return true;
        insideHead = false;
    }
  }
  return rendersHeadComponent(markup);
}

function checkSvelteRouteMetadata(sourceFile: SourceFile, page: SvelteKitPage, { report }: PerformanceRuleContext) {
  const markup = componentMarkup(page.component);
  if (!markup?.trim() || writesTitle(markup)) return;
  const layouts = routeDirectories(page).map((directory) => path.join(directory, '+layout.svelte'));
  if (layouts.some((layout) => fs.existsSync(layout) && writesTitle(componentMarkup(layout)))) return;
  // `src/app.html` is the template of every response, so a title there reaches each page.
  if (TEMPLATE_TITLE.test(readText(path.join(path.dirname(page.routesDirectory), 'app.html')) ?? '')) return;
  const node = firstScriptStatement(sourceFile);
  if (node)
    report(
      node,
      'svelte-missing-route-metadata',
      'This SvelteKit page and every `+layout.svelte` above it write no <title> in `<svelte:head>`, so the route is served without one and search results fall back to text the search engine picks. Add `<svelte:head><title>…</title><meta name="description" content="…" /></svelte:head>` here, or a title in a layout built from `page.data`.',
    );
}

type SsrOption = boolean | 'dynamic';

function exportedSsr(file: string, text: string): SsrOption | undefined {
  const source = bundled.createSourceFile(file, text, bundled.ScriptTarget.Latest);
  for (const statement of source.statements) {
    if (
      !bundled.isVariableStatement(statement) ||
      !statement.modifiers?.some((modifier) => modifier.kind === bundled.SyntaxKind.ExportKeyword)
    )
      continue;
    const declaration = statement.declarationList.declarations.find(
      ({ name }) => bundled.isIdentifier(name) && name.text === 'ssr',
    );
    if (!declaration) continue;
    const value = declaration.initializer && bundled.skipOuterExpressions(declaration.initializer);
    switch (value?.kind) {
      case bundled.SyntaxKind.FalseKeyword:
        return false;
      case bundled.SyntaxKind.TrueKeyword:
        return true;
      default:
        return 'dynamic';
    }
  }
}

function routeModuleSsr(directory: string, moduleName: string): SsrOption | undefined {
  for (const name of [moduleName, `${moduleName}.server`]) {
    for (const extension of SCRIPT_EXTENSIONS) {
      const file = path.join(directory, `${name}.${extension}`);
      const text = readText(file);
      if (text === undefined) continue;
      const option = exportedSsr(file, text);
      if (option !== undefined) return option;
    }
  }
}

// The page overrides its nearest layout, and the universal module takes priority within each pair.
function skipsServer(page: SvelteKitPage): boolean {
  const pageOption = routeModuleSsr(page.directory, '+page');
  if (pageOption !== undefined) return pageOption === false;
  for (const directory of routeDirectories(page)) {
    const option = routeModuleSsr(directory, '+layout');
    if (option !== undefined) return option === false;
  }
  return false;
}

// The initial value of a `let`, inside Svelte 5's `$state(...)` when present.
function initialValue(initializer: Expression | undefined): Expression | undefined {
  const value = unwrapExpression(initializer);
  if (!value || !ts.isCallExpression(value)) return value;
  const callee = unwrapExpression(value.expression);
  return ts.isIdentifier(callee) && callee.text === '$state' ? value.arguments[0] : value;
}

// Top-level `let` names of the page script that start without content: Svelte's component state. State initialized
// from `data` or another value already renders its content on the server.
function stateNames(sourceFile: SourceFile): Set<string> {
  const names = new Set<string>();
  for (const statement of sourceFile.statements) {
    if (!ts.isVariableStatement(statement) || !(statement.declarationList.flags & ts.NodeFlags.Let)) continue;
    for (const declaration of statement.declarationList.declarations)
      if (
        ts.isIdentifier(declaration.name) &&
        !isCredentialName(declaration.name.text) &&
        startsEmpty(initialValue(declaration.initializer))
      )
        names.add(declaration.name.text);
  }
  return names;
}

function onMountBody(node: Node, checker: CheckerAdapter) {
  if (!ts.isCallExpression(node) || importedName(node.expression, checker, SVELTE_MODULES) !== 'onMount') return;
  return hookCallbackBody(node);
}

function checkSvelteClientFetch(
  sourceFile: SourceFile,
  page: SvelteKitPage,
  { checker, report }: PerformanceRuleContext,
) {
  const states = stateNames(sourceFile);
  if (!states.size || skipsServer(page)) return;
  const markup = renderedComponentMarkup(page.component, 'svelte');
  if (!markup) return;
  // A page that renders server data can also show a live count without serving that count in its document.
  const hasServerData = markupReads(markup, 'svelte', 'data');
  const stateWrite = (node: Node) => {
    if (!ts.isBinaryExpression(node) || node.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
    const target = unwrapExpression(node.left);
    return ts.isIdentifier(target) && states.has(target.text) ? { state: target.text, value: node.right } : undefined;
  };
  const isFetch = (callee: Node) => isUnshadowedGlobal(callee, 'fetch', checker);
  excludeSetupPopulated(states, sourceFile, stateWrite);
  if (!states.size) return;
  walkAll(sourceFile, (node) => {
    const body = onMountBody(node, checker);
    const found = body && contentFetch(body, stateWrite, isFetch, checker);
    if (!found || ![...found.filledStates].some((state) => markupReads(markup, 'svelte', state, hasServerData))) return;
    report(
      found.fetchCall,
      'svelte-client-fetched-page-content',
      'This SvelteKit page fetches the content it renders inside `onMount`, which runs only in the browser, so the server HTML that crawlers and link previews read has none of it. Fetch it in a `load` function in `+page.ts` (or `+page.server.ts`) and render it from `data`.',
      CLIENT_FETCH_REASON,
    );
  });
}

function checkSvelteKitPage(sourceFile: SourceFile, context: PerformanceRuleContext): void {
  const page = svelteKitPage(sourceFile);
  if (!page) return;
  checkSvelteRouteMetadata(sourceFile, page, context);
  checkSvelteClientFetch(sourceFile, page, context);
}

export { checkSvelteKitPage };
