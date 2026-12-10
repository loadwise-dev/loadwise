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
  renderedComponentMarkup,
  rendersHeadComponent,
  scriptComponent,
  startsEmpty,
} from './component-pages.js';
import { hasPrivateSegment, inPrivatePackage } from './next-routes.js';
import { exportedLoadName } from './sveltekit-load.js';

const PAGE = /^(src\/routes)\/(?:(.*)\/)?\+page(?:@([^/]*))?\.svelte$/i;
const LAYOUT_FILE = /^\+layout(?:@([^/]*))?\.svelte$/i;
const SVELTE_HEAD_BLOCK = /<svelte:head\b[^>]*>([\s\S]*?)<\/svelte:head>/gi;
const SCRIPT_EXTENSIONS = ['ts', 'js'];
const SVELTE_MODULES = ['svelte'];
const TEMPLATE_TITLE = /<title\b[^>]*>\s*[^<\s]/i;

interface SvelteKitPage {
  component: string;
  directory: string;
  routesDirectory: string;
  resetTarget?: string;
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
  return { component: page.component, directory, routesDirectory, resetTarget: match[3] };
}

function jumpToResetTarget(
  fromDirectory: string,
  routesDirectory: string,
  target: string,
  includeStart = false,
): string | undefined {
  const rootResolved = path.resolve(routesDirectory);
  if (target === '') return routesDirectory;
  for (let current = includeStart ? fromDirectory : path.dirname(fromDirectory); ;) {
    if (path.basename(current) === target) return current;
    if (path.resolve(current) === rootResolved) return undefined;
    const parent = path.dirname(current);
    if (parent === current) return undefined;
    current = parent;
  }
}

function layoutComponentInDirectory(directory: string): { file: string; resetTarget?: string } | undefined {
  const defaultLayout = path.join(directory, '+layout.svelte');
  if (fs.existsSync(defaultLayout)) return { file: defaultLayout };
  try {
    for (const entry of fs.readdirSync(directory)) {
      const match = LAYOUT_FILE.exec(entry);
      if (match) return { file: path.join(directory, entry), resetTarget: match[1] };
    }
  } catch {
    return undefined;
  }
  return undefined;
}

// Effective layout directories from nearest to root, respecting SvelteKit `+page@` / `+layout@` resets.
function effectiveLayoutDirectories({ directory, routesDirectory, resetTarget }: SvelteKitPage): string[] {
  const rootResolved = path.resolve(routesDirectory);
  const directories: string[] = [];
  let current: string | undefined =
    resetTarget !== undefined ? jumpToResetTarget(directory, routesDirectory, resetTarget, true) : directory;
  const visited = new Set<string>();
  while (current) {
    const resolved = path.resolve(current);
    if (visited.has(resolved)) break;
    visited.add(resolved);
    directories.push(current);
    if (resolved === rootResolved) break;
    const layoutInfo = layoutComponentInDirectory(current);
    if (layoutInfo?.resetTarget !== undefined) {
      current = jumpToResetTarget(current, routesDirectory, layoutInfo.resetTarget);
      continue;
    }
    const parent = path.dirname(current);
    if (parent === current) break;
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

function checkSvelteRouteMetadata(sourceFile: SourceFile, page: SvelteKitPage, { report }: PerformanceRuleContext) {
  const markup = componentMarkup(page.component);
  if (!markup?.trim() || writesTitle(markup)) return;
  for (const directory of effectiveLayoutDirectories(page)) {
    const layoutInfo = layoutComponentInDirectory(directory);
    if (!layoutInfo) continue;
    const outcome = componentMarkupOutcome(layoutInfo.file);
    if (outcome.status === 'unreadable' || (outcome.status === 'ok' && writesTitle(outcome.markup))) return;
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

type SsrOption = boolean | 'dynamic';

function ssrOptionFromInitializer(initializer: bundled.Expression | undefined): SsrOption {
  const value = initializer && bundled.skipOuterExpressions(initializer);
  switch (value?.kind) {
    case bundled.SyntaxKind.FalseKeyword:
      return false;
    case bundled.SyntaxKind.TrueKeyword:
      return true;
    default:
      return 'dynamic';
  }
}

function bindingNames(name: bundled.BindingName): string[] {
  if (bundled.isIdentifier(name)) return [name.text];
  const names: string[] = [];
  for (const element of name.elements) {
    if (bundled.isBindingElement(element)) names.push(...bindingNames(element.name));
  }
  return names;
}

// Names the statements bind in their own scope, without descending into nested functions and blocks.
function blockDeclares(statements: readonly bundled.Statement[], name: string): boolean {
  return statements.some((statement) => {
    if (bundled.isVariableStatement(statement))
      return statement.declarationList.declarations.some((declaration) =>
        bindingNames(declaration.name).includes(name),
      );
    if (bundled.isFunctionDeclaration(statement) || bundled.isClassDeclaration(statement))
      return statement.name?.text === name;
    return false;
  });
}

// A write reaches the file-scope binding only when no enclosing parameter or declaration shadows that name first.
function shadowsName(identifier: bundled.Identifier, source: bundled.SourceFile): boolean {
  for (
    let current: bundled.Node | undefined = identifier.parent;
    current && current !== source;
    current = current.parent
  ) {
    if (
      bundled.isFunctionLike(current) &&
      current.parameters.some((p) => bindingNames(p.name).includes(identifier.text))
    )
      return true;
    if (
      (bundled.isBlock(current) || bundled.isSourceFile(current)) &&
      blockDeclares(current.statements, identifier.text)
    )
      return true;
    if (bundled.isCatchClause(current) && current.variableDeclaration)
      if (bindingNames(current.variableDeclaration.name).includes(identifier.text)) return true;
  }
  return false;
}

function recordObjectDestructuring(
  objectNode: bundled.ObjectLiteralExpression,
  record: (target: bundled.Expression) => void,
  reassigned: Set<string>,
  source: bundled.SourceFile,
): void {
  for (const property of objectNode.properties) {
    if (bundled.isShorthandPropertyAssignment(property)) {
      if (!shadowsName(property.name, source)) reassigned.add(property.name.text);
    } else if (bundled.isPropertyAssignment(property)) {
      record(property.initializer);
    } else if (bundled.isSpreadAssignment(property)) {
      record(property.expression);
    }
  }
}

function reassignedIdentifiers(source: bundled.SourceFile): Set<string> {
  const reassigned = new Set<string>();
  function record(target: bundled.Expression) {
    const node = bundled.skipOuterExpressions(target);
    if (bundled.isIdentifier(node)) {
      if (!shadowsName(node, source)) reassigned.add(node.text);
      return;
    }
    if (bundled.isArrayLiteralExpression(node)) {
      for (const element of node.elements) {
        if (bundled.isSpreadElement(element)) record(element.expression);
        else if (!bundled.isOmittedExpression(element)) record(element);
      }
      return;
    }
    if (bundled.isObjectLiteralExpression(node)) {
      recordObjectDestructuring(node, record, reassigned, source);
      return;
    }
    if (bundled.isBinaryExpression(node) && node.operatorToken.kind === bundled.SyntaxKind.EqualsToken) {
      record(node.left);
    }
  }
  function visit(node: bundled.Node) {
    if (
      bundled.isBinaryExpression(node) &&
      node.operatorToken.kind >= bundled.SyntaxKind.FirstAssignment &&
      node.operatorToken.kind <= bundled.SyntaxKind.LastAssignment
    ) {
      record(node.left);
    } else if (
      (bundled.isPrefixUnaryExpression(node) || bundled.isPostfixUnaryExpression(node)) &&
      (node.operator === bundled.SyntaxKind.PlusPlusToken || node.operator === bundled.SyntaxKind.MinusMinusToken)
    ) {
      record(node.operand);
    }
    bundled.forEachChild(node, visit);
  }
  visit(source);
  return reassigned;
}

function exportedSsr(file: string, text: string): SsrOption | undefined {
  return withSyntax(bundled, () => {
    const source = bundled.createSourceFile(file, text, bundled.ScriptTarget.Latest, true);
    const reassigned = reassignedIdentifiers(source);
    const localValues = new Map<string, SsrOption>();
    for (const statement of source.statements) {
      if (!bundled.isVariableStatement(statement)) continue;
      const isExported = Boolean(
        statement.modifiers?.some((modifier) => modifier.kind === bundled.SyntaxKind.ExportKeyword),
      );
      for (const declaration of statement.declarationList.declarations) {
        if (!bundled.isIdentifier(declaration.name)) continue;
        const option = reassigned.has(declaration.name.text)
          ? 'dynamic'
          : ssrOptionFromInitializer(declaration.initializer);
        if (isExported && declaration.name.text === 'ssr') return option;
        localValues.set(declaration.name.text, option);
      }
    }
    for (const statement of source.statements) {
      if (
        !bundled.isExportDeclaration(statement) ||
        statement.moduleSpecifier ||
        !statement.exportClause ||
        !bundled.isNamedExports(statement.exportClause)
      )
        continue;
      const specifier = statement.exportClause.elements.find((element) => element.name.text === 'ssr');
      if (!specifier) continue;
      const localName = (specifier.propertyName ?? specifier.name).text;
      if (reassigned.has(localName)) return 'dynamic';
      return localValues.get(localName) ?? 'dynamic';
    }
    return undefined;
  });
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
  return undefined;
}

// The page overrides its nearest layout, and the universal module takes priority within each pair.
function skipsServer(page: SvelteKitPage): boolean | 'unknown' {
  const pageOption = routeModuleSsr(page.directory, '+page');
  if (pageOption !== undefined) return pageOption === 'dynamic' ? 'unknown' : pageOption === false;
  for (const directory of effectiveLayoutDirectories(page)) {
    const option = routeModuleSsr(directory, '+layout');
    if (option !== undefined) return option === 'dynamic' ? 'unknown' : option === false;
  }
  return false;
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
  return hookCallbackBody(node, checker);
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
  const pageModules = ['+page', '+page.server'];
  if (
    pageModules.some((name) =>
      SCRIPT_EXTENSIONS.some((extension) => routeModuleExportsLoad(path.join(page.directory, `${name}.${extension}`))),
    )
  )
    return true;
  return effectiveLayoutDirectories(page).some((directory) =>
    ['+layout', '+layout.server'].some((name) =>
      SCRIPT_EXTENSIONS.some((extension) => routeModuleExportsLoad(path.join(directory, `${name}.${extension}`))),
    ),
  );
}

function checkSvelteClientFetch(
  sourceFile: SourceFile,
  page: SvelteKitPage,
  { checker, report }: PerformanceRuleContext,
) {
  const { names: states, arrays, symbols } = stateNames(sourceFile, checker);
  if (!states.size || skipsServer(page) !== false) return;
  const markup = renderedComponentMarkup(page.component, 'svelte');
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
