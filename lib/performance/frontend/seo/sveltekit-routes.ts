// SvelteKit page rules, read from the script of a `src/routes/**/+page.svelte`:
// - svelte-missing-route-metadata: neither the page nor any `+layout.svelte` above it writes a <title> in
//   `<svelte:head>`, so the route is served without one.
// - svelte-client-fetched-page-content: the page fills rendered state from a `fetch` inside `onMount`, which runs
//   only in the browser, so the server HTML that crawlers and link previews read lacks that content.
import fs from 'node:fs';
import path from 'node:path';
import * as bundled from 'typescript';
import { ts, withSyntax } from '../../engine/compiler.js';
import { isUnshadowedGlobal, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, PerformanceRuleContext, SymbolAdapter } from '../../../shared/types.js';
import type { Expression, Node, SourceFile } from 'typescript';
import { importedName, walkAll } from '../frontend-helpers.js';
import { CLIENT_FETCH_REASON, componentWrite, contentFetch, isCredentialName } from './client-fetched-content.js';
import {
  componentMarkup,
  componentMarkupOutcome,
  excludeSetupPopulated,
  firstScriptStatement,
  hookCallbackBody,
  markupReads,
  packageDependsOn,
  readText,
  readTextOutcome,
  rendersHeadComponent,
  scriptComponent,
  startsEmpty,
} from './component-pages.js';
import { hasPrivateSegment, inPrivatePackage } from './next-routes.js';
import { exportedLoadName } from './sveltekit-load.js';

const PAGE = /^(src\/routes)\/(?:(.*)\/)?\+page\.svelte$/i;
const SVELTE_HEAD_BLOCK = /<svelte:head\b[^>]*>([\s\S]*?)<\/svelte:head>/gi;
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
  const cleaned = stripHtmlComments(markup);
  for (const [, headBody] of cleaned.matchAll(SVELTE_HEAD_BLOCK)) {
    if (TEMPLATE_TITLE.test(headBody)) return true;
  }
  return rendersHeadComponent(markup);
}

function stripHtmlComments(text: string): string {
  const parts: string[] = [];
  let cursor = 0;
  for (let start = text.indexOf('<!--'); start !== -1; start = text.indexOf('<!--', cursor)) {
    parts.push(text.slice(cursor, start));
    const end = text.indexOf('-->', start + 4);
    if (end === -1) {
      cursor = text.length;
      break;
    }
    cursor = end + 3;
  }
  parts.push(text.slice(cursor));
  return parts.join('');
}

function layoutInDirectory(directory: string): { file: string; resetTarget?: string } | undefined {
  try {
    const entries = fs.readdirSync(directory);
    const reset = entries.find((name) => /^\+layout@(.*)\.svelte$/i.test(name));
    const match = reset ? /^\+layout@(.*)\.svelte$/i.exec(reset) : null;
    if (reset && match) return { file: path.join(directory, reset), resetTarget: match[1] };
    if (entries.includes('+layout.svelte')) return { file: path.join(directory, '+layout.svelte') };
  } catch {
    const fallback = path.join(directory, '+layout.svelte');
    return fs.existsSync(fallback) ? { file: fallback } : undefined;
  }
}

function checkSvelteRouteMetadata(sourceFile: SourceFile, page: SvelteKitPage, { report }: PerformanceRuleContext) {
  const markup = componentMarkup(page.component);
  if (!markup?.trim() || writesTitle(markup)) return;
  const directories = routeDirectories(page);
  for (let i = 0; i < directories.length; i++) {
    const layout = layoutInDirectory(directories[i]);
    if (!layout) continue;
    const outcome = componentMarkupOutcome(layout.file);
    if (outcome.status === 'unreadable' || (outcome.status === 'ok' && writesTitle(outcome.markup))) return;
    if (layout.resetTarget === undefined) continue;
    if (layout.resetTarget === '') {
      if (i >= directories.length - 1) break;
      i = directories.length - 2;
      continue;
    }
    const targetIndex = directories.findIndex((dir, idx) => idx > i && path.basename(dir) === layout.resetTarget);
    if (targetIndex === -1) break;
    i = targetIndex - 1;
  }
  // `src/app.html` is the template of every response, so a title there reaches each page.
  const appHtml = readTextOutcome(path.join(path.dirname(page.routesDirectory), 'app.html'));
  if (appHtml.status === 'unreadable') return;
  if (appHtml.status === 'ok' && TEMPLATE_TITLE.test(stripHtmlComments(appHtml.text))) return;
  const node = firstScriptStatement(sourceFile);
  if (node)
    report(
      node,
      'svelte-missing-route-metadata',
      'This SvelteKit page and every `+layout.svelte` above it write no <title> in `<svelte:head>`, so the route is served without one and search results fall back to text the search engine picks. Add `<svelte:head><title>…</title><meta name="description" content="…" /></svelte:head>` here, or a title in a layout built from `page.data`.',
    );
}

function moduleDisablesSsr(file: string): boolean {
  const source = readText(file);
  if (source === undefined) return false;
  return withSyntax(bundled, () => {
    const module = bundled.createSourceFile(file, source, bundled.ScriptTarget.Latest, true);
    return module.statements.some((statement) => {
      if (
        !bundled.isVariableStatement(statement) ||
        !statement.modifiers?.some((modifier) => modifier.kind === bundled.SyntaxKind.ExportKeyword) ||
        !(statement.declarationList.flags & bundled.NodeFlags.Const)
      )
        return false;
      return statement.declarationList.declarations.some(
        (declaration) =>
          bundled.isIdentifier(declaration.name) &&
          declaration.name.text === 'ssr' &&
          declaration.initializer !== undefined &&
          bundled.skipOuterExpressions(declaration.initializer).kind === bundled.SyntaxKind.FalseKeyword,
      );
    });
  });
}

// A page or layout module can turn server rendering off. A sibling load can serve other data while this state
// still starts empty and is populated only in the browser.
function skipsServer(page: SvelteKitPage): boolean {
  return routeDirectories(page).some((directory) =>
    (directory === page.directory
      ? ['+page', '+page.server', '+layout', '+layout.server']
      : ['+layout', '+layout.server']
    ).some((name) =>
      SCRIPT_EXTENSIONS.some((extension) => moduleDisablesSsr(path.join(directory, `${name}.${extension}`))),
    ),
  );
}

// The initial value of a `let`, inside Svelte 5's `$state(...)` when present.
function stateRune(initializer: Expression | undefined, checker: CheckerAdapter) {
  const value = unwrapExpression(initializer);
  if (value && ts.isCallExpression(value) && isUnshadowedGlobal(unwrapExpression(value.expression), '$state', checker))
    return value;
}

// Top-level `let` names of the page script that start without content: Svelte's component state. State initialized
// from `data` or another value already renders its content on the server.
function stateNames(sourceFile: SourceFile, checker: CheckerAdapter) {
  const names = new Set<string>();
  const arrays = new Set<string>();
  const symbols = new Map<string, SymbolAdapter | undefined>();
  for (const statement of sourceFile.statements) {
    if (!ts.isVariableStatement(statement) || !(statement.declarationList.flags & ts.NodeFlags.Let)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (!ts.isIdentifier(declaration.name) || isCredentialName(declaration.name.text)) continue;
      const rune = stateRune(declaration.initializer, checker);
      const initial = rune ? rune.arguments[0] : declaration.initializer;
      if (!startsEmpty(initial)) continue;
      names.add(declaration.name.text);
      symbols.set(declaration.name.text, checker.getSymbolAtLocation(declaration.name));
      if (rune && initial && ts.isArrayLiteralExpression(unwrapExpression(initial))) arrays.add(declaration.name.text);
    }
  }
  return { names, arrays, symbols };
}

function onMountBody(node: Node, checker: CheckerAdapter) {
  if (!ts.isCallExpression(node) || importedName(node.expression, checker, SVELTE_MODULES) !== 'onMount') return;
  return hookCallbackBody(node);
}

// SvelteKit passes its load result through a legacy export or a Svelte 5 props binding.
function receivesPageData(sourceFile: SourceFile, checker: CheckerAdapter): boolean {
  return sourceFile.statements.some((statement) => {
    if (!ts.isVariableStatement(statement)) return false;
    return statement.declarationList.declarations.some((declaration) => {
      const { name, initializer } = declaration;
      if (ts.isIdentifier(name))
        return (
          name.text === 'data' &&
          !!(statement.declarationList.flags & ts.NodeFlags.Let) &&
          !!(ts.getCombinedModifierFlags(declaration) & ts.ModifierFlags.Export)
        );
      const value = unwrapExpression(initializer);
      return (
        ts.isObjectBindingPattern(name) &&
        name.elements.some(
          (element) => !element.propertyName && ts.isIdentifier(element.name) && element.name.text === 'data',
        ) &&
        value !== undefined &&
        ts.isCallExpression(value) &&
        isUnshadowedGlobal(unwrapExpression(value.expression), '$props', checker)
      );
    });
  });
}

function routeModuleExportsLoad(file: string): boolean {
  const source = readText(file);
  if (source === undefined) return false;
  return withSyntax(bundled, () => {
    const module = bundled.createSourceFile(file, source, bundled.ScriptTarget.Latest, true);
    return exportedLoadName(module, true) !== undefined;
  });
}

function hasRouteLoad(page: SvelteKitPage): boolean {
  return routeDirectories(page).some((directory) => {
    const modules =
      directory === page.directory
        ? ['+page', '+page.server', '+layout', '+layout.server']
        : ['+layout', '+layout.server'];
    return modules.some((name) =>
      SCRIPT_EXTENSIONS.some((extension) => routeModuleExportsLoad(path.join(directory, `${name}.${extension}`))),
    );
  });
}

function checkSvelteClientFetch(
  sourceFile: SourceFile,
  page: SvelteKitPage,
  { checker, report }: PerformanceRuleContext,
) {
  const { names: states, arrays, symbols } = stateNames(sourceFile, checker);
  if (!states.size || skipsServer(page)) return;
  const markup = componentMarkup(page.component);
  if (!markup) return;
  // A page that renders server data can also show a live count without serving that count in its document.
  const hasServerData =
    markupReads(markup, 'svelte', 'data') && receivesPageData(sourceFile, checker) && hasRouteLoad(page);
  const stateWrite = (node: Node) => {
    const write = componentWrite(node);
    if (!write) return;
    const { target, value, append } = write;
    if (
      ts.isIdentifier(target) &&
      states.has(target.text) &&
      symbols.get(target.text) === checker.getSymbolAtLocation(target) &&
      (!append || arrays.has(target.text))
    )
      return { state: target.text, value };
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
