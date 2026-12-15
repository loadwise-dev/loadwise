import fs from 'node:fs';
import path from 'node:path';
import { ts } from '../../shared/analysis/compiler.js';
import {
  constInitializer,
  isUnshadowedGlobal,
  staticPropertyName,
  symbolOf,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { hasUseClientDirective, packageUsesNext } from '../../shared/analysis/execution-context.js';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { Block, CallExpression, Expression, Node, SourceFile, Statement } from 'typescript';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

interface FetchRead {
  call: CallExpression;
  url: string;
  response: Node;
}

// Options that only tune caching or how the response is read; anything else (a body, a dynamic method) may make
// the request a write or tie it to the previous one.
const READ_ONLY_OPTIONS = new Set(['cache', 'next', 'headers']);
const BODY_READERS = new Set(['json', 'text', 'blob', 'arrayBuffer', 'formData']);
const APP_ROUTER_FILE = /^(?:src\/)?app\/(?:.*\/)?(?:page|layout)\.[cm]?[jt]sx?$/i;
const PAGES_ROUTER_FILE = /^(?:src\/)?pages\/(?!api\/).+\.[cm]?[jt]sx?$/i;
const ROUTE_FILE_NAME = /\/(?:page|layout)\.[cm]?[jt]sx?$|\/pages\/.+\.[cm]?[jt]sx?$/i;
// Pages Router functions Next runs on the server before rendering: per request, or at build and revalidation time.
const PAGES_DATA_FUNCTIONS = new Set(['getServerSideProps', 'getStaticProps']);

const ABSOLUTE_URL = /^https?:\/\//i;
// `/api/items`: a path on the app's own origin, which a framework's server-side `fetch` resolves.
const ROOT_RELATIVE_URL = /^\/(?!\/)/;

// How one framework's server data functions issue requests, and which rule reports them.
interface FetchShape {
  ruleId: string;
  isFetch: (callee: Expression) => boolean;
  rootRelative: boolean;
}

function isModuleLevel(declaration: Node): boolean {
  if (ts.isImportSpecifier(declaration) || ts.isImportClause(declaration) || ts.isNamespaceImport(declaration))
    return true;
  return ts.isVariableDeclaration(declaration) && ts.isSourceFile(declaration.parent.parent.parent);
}

// `${API}` or `${process.env.API_URL}`: a value from module scope (a top-level constant, an import or
// `process.env`) that configures a base URL. A page parameter such as `${params.slug}` may be a relative path.
function isConfiguredBase(expression: Expression, checker: CheckerAdapter): boolean {
  let root = unwrapExpression(expression);
  while (ts.isPropertyAccessExpression(root)) root = unwrapExpression(root.expression);
  if (!ts.isIdentifier(root)) return false;
  if (isUnshadowedGlobal(root, 'process', checker)) return true;
  const declarations = checker.getSymbolAtLocation(root)?.declarations ?? [];
  return declarations.length > 0 && declarations.every(isModuleLevel);
}

// A GET whose URL is absolute: a string literal, or a template that is not built from a value this page computed
// and either starts with `http(s)://` or starts with a configured base URL.
function readUrl(
  expression: Expression | undefined,
  checker: CheckerAdapter,
  rootRelative: boolean,
): string | undefined {
  const url = unwrapExpression(expression);
  if (!url) return;
  const isFixedBase = (text: string) => ABSOLUTE_URL.test(text) || (rootRelative && ROOT_RELATIVE_URL.test(text));
  if (ts.isStringLiteralLike(url)) return isFixedBase(url.text) ? url.text : undefined;
  if (!ts.isTemplateExpression(url)) return;
  // `${'items'}` substitutions are text too, so the URL compares equal to the plain literal it spells.
  const literals = url.templateSpans.map((span) => unwrapExpression(span.expression));
  if (literals.every(ts.isStringLiteralLike)) {
    const text =
      url.head.text + url.templateSpans.map((span, index) => literals[index].text + span.literal.text).join('');
    return isFixedBase(text) ? text : undefined;
  }
  const absolute =
    isFixedBase(url.head.text) || (url.head.text === '' && isConfiguredBase(url.templateSpans[0].expression, checker));
  return absolute ? url.getText() : undefined;
}

function isGetOptions(expression: Expression | undefined): boolean {
  const options = unwrapExpression(expression);
  if (!options) return true;
  if (!ts.isObjectLiteralExpression(options)) return false;
  return options.properties.every((property) => {
    if (!ts.isPropertyAssignment(property)) return false;
    const name = staticPropertyName(property.name);
    if (name === 'method') {
      const value = unwrapExpression(property.initializer);
      return ts.isStringLiteralLike(value) && value.text.toUpperCase() === 'GET';
    }
    return name !== undefined && READ_ONLY_OPTIONS.has(name);
  });
}

// The variable or object an assignment or `++`/`--` writes, or the function or receiver a call may change
// (`tokens.set(value)`, `setToken(value)`), if the node is one.
function writeTarget(node: Node): Node | undefined {
  if (ts.isBinaryExpression(node) && ts.isAssignmentOperator(node.operatorToken.kind)) return node.left;
  if (ts.isCallExpression(node) || ts.isDeleteExpression(node)) return node.expression;
  if (!ts.isPrefixUnaryExpression(node) && !ts.isPostfixUnaryExpression(node)) return;
  const increments = node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken;
  return increments ? node.operand : undefined;
}

function declaredOutside(declaration: Node, callback: Node): boolean {
  return (
    declaration.getSourceFile() !== callback.getSourceFile() ||
    declaration.pos < callback.pos ||
    declaration.end > callback.end
  );
}

// Bounds how far a chain of callback-local aliases is followed; a longer one counts as reaching outer state.
const MAX_ALIAS_DEPTH = 8;

// One `.then` callback being checked, with each callback-local declaration's answer kept so a binding that many others
// read is resolved once.
interface AliasScope {
  callback: Node;
  checker: CheckerAdapter;
  aliasesOuter: Map<Node, boolean>;
}

// `new Headers()` builds a fresh object from a library class; a class this project declares may hand back anything.
function isLibraryConstructor(node: Node, declarations: readonly Node[]): boolean {
  const parent = node.parent;
  if (!ts.isNewExpression(parent) || parent.expression !== node) return false;
  return declarations.length > 0 && declarations.every((declaration) => declaration.getSourceFile().isDeclarationFile);
}

// True when `expression` reads a name declared outside the callback, one it cannot resolve, or a callback-local alias
// of outer state (`const a = request; const b = a;`). Only arguments can carry outer state into a library `new`.
function readsOuterName(expression: Node, scope: AliasScope, depth: number): boolean {
  let reads = false;
  const visit = (node: Node): void => {
    if (reads || ts.isTypeNode(node)) return;
    const parent = node.parent;
    const isPropertyName =
      (ts.isPropertyAssignment(parent) || ts.isPropertyAccessExpression(parent)) && parent.name === node;
    if (ts.isIdentifier(node) && !isPropertyName && !isUnshadowedGlobal(node, 'undefined', scope.checker)) {
      const declarations = symbolOf(node, scope.checker)?.declarations ?? [];
      reads =
        !isLibraryConstructor(node, declarations) &&
        (declarations.length === 0 ||
          declarations.some(
            (declaration) =>
              declaredOutside(declaration, scope.callback) || mayAliasOuterState(declaration, scope, depth + 1),
          ));
    }
    ts.forEachChild(node, visit);
  };
  visit(expression);
  return reads;
}

// `const headers = context.req.headers` inside the callback still points at the page's object, so a write through
// it changes outer state. Only a `const` whose value reads nothing from outside the callback is its own. An answer
// being worked out counts as outer, so a binding that refers to itself does not loop.
function mayAliasOuterState(declaration: Node, scope: AliasScope, depth: number): boolean {
  if (depth > MAX_ALIAS_DEPTH) return true;
  const known = scope.aliasesOuter.get(declaration);
  if (known !== undefined) return known;
  scope.aliasesOuter.set(declaration, true);
  const aliasesOuter = declarationMayAliasOuterState(declaration, scope, depth);
  scope.aliasesOuter.set(declaration, aliasesOuter);
  return aliasesOuter;
}

function declarationMayAliasOuterState(declaration: Node, scope: AliasScope, depth: number): boolean {
  // `function pick() { return request.headers; }` declared in the callback returns what its body reads.
  if (ts.isFunctionDeclaration(declaration)) return !declaration.body || readsOuterName(declaration.body, scope, depth);
  let variable: Node = declaration;
  const defaults: Expression[] = [];
  while (ts.isBindingElement(variable) || ts.isObjectBindingPattern(variable) || ts.isArrayBindingPattern(variable)) {
    if (ts.isBindingElement(variable) && variable.initializer) defaults.push(variable.initializer);
    variable = variable.parent;
  }
  // `{ headers = request.headers }` or `(response, extra = request) => ...`: a default may supply an outer object.
  if (ts.isParameter(variable) && variable.initializer) defaults.push(variable.initializer);
  if (defaults.some((value) => readsOuterName(value, scope, depth))) return true;
  if (!ts.isVariableDeclaration(variable)) return false;
  const list = variable.parent;
  if (!ts.isVariableDeclarationList(list) || !(list.flags & ts.NodeFlags.Const)) return true;
  const loop = list.parent;
  const value = ts.isForOfStatement(loop) || ts.isForInStatement(loop) ? loop.expression : variable.initializer;
  return !value || readsOuterName(value, scope, depth);
}

// `.then(saveToken)`: a named callback is read through its declaration in this file. Any other value's effect is
// unknown.
function callbackFunction(argument: Expression, checker: CheckerAdapter): Node | undefined {
  const callback = unwrapExpression(argument);
  if (ts.isArrowFunction(callback) || ts.isFunctionExpression(callback)) return callback;
  if (!ts.isIdentifier(callback)) return;
  const declarations = checker.getSymbolAtLocation(callback)?.declarations ?? [];
  if (declarations.length !== 1) return;
  const [declaration] = declarations;
  if (ts.isFunctionDeclaration(declaration)) return declaration.body ? declaration : undefined;
  const initializer = constInitializer(callback, checker);
  return initializer && (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer))
    ? initializer
    : undefined;
}

// `.then(async (response) => { token = await response.text(); })` can set state the next request reads, so a
// callback that writes or calls anything declared outside itself, directly or through a local alias, ties the
// requests together. `.then(onFulfilled, undefined)` passes no second callback.
function writesOuterState(argument: Expression, checker: CheckerAdapter): boolean {
  if (isUnshadowedGlobal(unwrapExpression(argument), 'undefined', checker)) return false;
  const callback = callbackFunction(argument, checker);
  if (!callback) return true;
  const scope: AliasScope = { callback, checker, aliasesOuter: new Map() };
  let writes = false;
  const visit = (node: Node): void => {
    if (writes) return;
    const target = writeTarget(node);
    if (target) {
      const written = unwrapExpression(target);
      let root = written;
      while (ts.isPropertyAccessExpression(root) || ts.isElementAccessExpression(root))
        root = unwrapExpression(root.expression);
      const declarations = ts.isIdentifier(root) ? (checker.getSymbolAtLocation(root)?.declarations ?? []) : [];
      // Reassigning a local name changes nothing outside; writing through it changes what it points at.
      const throughAlias = root !== written;
      writes =
        declarations.length === 0 ||
        declarations.some(
          (declaration) =>
            declaredOutside(declaration, callback) || (throughAlias && mayAliasOuterState(declaration, scope, 0)),
        );
    }
    ts.forEachChild(node, visit);
  };
  visit(callback);
  return writes;
}

// `fetch(url)`, `fetch(url).then(...)` or `(await fetch(url)).json()`: the fetch call the statement waits on.
function awaitedFetch(expression: Expression, shape: FetchShape, checker: CheckerAdapter): CallExpression | undefined {
  const call = unwrapExpression(expression);
  if (!ts.isCallExpression(call)) return;
  if (shape.isFetch(unwrapExpression(call.expression))) return call;
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const receiver = unwrapExpression(callee.expression);
  if (callee.name.text === 'then')
    return call.arguments.some((argument) => writesOuterState(argument, checker))
      ? undefined
      : awaitedFetch(receiver, shape, checker);
  if (BODY_READERS.has(callee.name.text) && ts.isAwaitExpression(receiver))
    return awaitedFetch(receiver.expression, shape, checker);
}

// True when an argument reads a value declared inside the page body, so the request may need an earlier result.
function readsPageLocal(call: CallExpression, body: Block, checker: CheckerAdapter): boolean {
  let reads = false;
  const visit = (node: Node): void => {
    if (reads) return;
    const parent = node.parent;
    const isPropertyName =
      (ts.isPropertyAssignment(parent) || ts.isPropertyAccessExpression(parent)) && parent.name === node;
    if (ts.isIdentifier(node) && !isPropertyName) {
      const declarations = checker.getSymbolAtLocation(node)?.declarations ?? [];
      reads = declarations.some((declaration) => !declaredOutside(declaration, body));
    }
    ts.forEachChild(node, visit);
  };
  call.arguments.forEach(visit);
  return reads;
}

function awaitedGet(
  statement: Statement,
  body: Block,
  shape: FetchShape,
  checker: CheckerAdapter,
): FetchRead | undefined {
  if (!ts.isVariableStatement(statement) || statement.declarationList.declarations.length !== 1) return;
  const [binding] = statement.declarationList.declarations;
  if (!ts.isIdentifier(binding.name)) return;
  const awaited = unwrapExpression(binding.initializer);
  if (!awaited || !ts.isAwaitExpression(awaited)) return;
  const call = awaitedFetch(awaited.expression, shape, checker);
  if (!call || call.arguments.length > 2 || !isGetOptions(call.arguments[1])) return;
  const url = readUrl(call.arguments[0], checker, shape.rootRelative);
  if (!url || readsPageLocal(call, body, checker)) return;
  return { call, url, response: binding };
}

// `const { token = (authorization = fallback) } = ...`: a default or computed key in the pattern may write, call or
// wait, which can change what the next request reads.
function bindingHasEffects(name: Node): boolean {
  let effects = false;
  const visit = (node: Node): void => {
    if (effects) return;
    effects =
      writeTarget(node) !== undefined ||
      ts.isNewExpression(node) ||
      ts.isDeleteExpression(node) ||
      ts.isAwaitExpression(node) ||
      ts.isYieldExpression(node) ||
      ts.isTaggedTemplateExpression(node);
    ts.forEachChild(node, visit);
  };
  visit(name);
  return effects;
}

// `const body = await response.json()` on the previous response only reads it, so the next request is still
// independent of everything but that response.
function readsPreviousBody(statement: Statement, previous: FetchRead, checker: CheckerAdapter): boolean {
  if (!ts.isVariableStatement(statement) || statement.declarationList.declarations.length !== 1) return false;
  const [declaration] = statement.declarationList.declarations;
  if (bindingHasEffects(declaration.name)) return false;
  const awaited = unwrapExpression(declaration.initializer);
  if (!awaited || !ts.isAwaitExpression(awaited)) return false;
  const call = unwrapExpression(awaited.expression);
  if (!ts.isCallExpression(call) || call.arguments.length) return false;
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !BODY_READERS.has(callee.name.text)) return false;
  const receiver = unwrapExpression(callee.expression);
  return ts.isIdentifier(receiver) && checker.getSymbolAtLocation(receiver)?.declarations?.[0] === previous.response;
}

function asyncArrowBody(expression: Expression | undefined): Block | undefined {
  const arrow = unwrapExpression(expression);
  if (!arrow || !ts.isArrowFunction(arrow) || !ts.isBlock(arrow.body)) return;
  if (ts.getCombinedModifierFlags(arrow) & ts.ModifierFlags.Async) return arrow.body;
}

// A default export names the page through an exported function, an inline arrow, a top-level const arrow or a
// top-level async function declaration.
function defaultAsyncPageBody(sourceFile: SourceFile): Block | undefined {
  // Read per call: the native engine swaps `ts` after modules load.
  const defaultAsync = ts.ModifierFlags.Default | ts.ModifierFlags.Async;
  for (const statement of sourceFile.statements) {
    if (ts.isFunctionDeclaration(statement)) {
      const flags = ts.getCombinedModifierFlags(statement);
      if ((flags & defaultAsync) === defaultAsync) return statement.body;
      continue;
    }
    if (!ts.isExportAssignment(statement) || statement.isExportEquals) continue;
    const exported = unwrapExpression(statement.expression);
    if (!ts.isIdentifier(exported)) return asyncArrowBody(exported);
    return (
      asyncArrowBody(topLevelConstInitializer(sourceFile, exported.text)) ??
      topLevelAsyncFunctionBody(sourceFile, exported.text)
    );
  }
}

function topLevelAsyncFunctionBody(sourceFile: SourceFile, name: string): Block | undefined {
  for (const statement of sourceFile.statements) {
    if (!ts.isFunctionDeclaration(statement) || statement.name?.text !== name || !statement.body) continue;
    return ts.getCombinedModifierFlags(statement) & ts.ModifierFlags.Async ? statement.body : undefined;
  }
}

function topLevelConstInitializer(sourceFile: SourceFile, name: string): Expression | undefined {
  for (const statement of sourceFile.statements) {
    if (!ts.isVariableStatement(statement) || !(statement.declarationList.flags & ts.NodeFlags.Const)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (ts.isIdentifier(declaration.name) && declaration.name.text === name) return declaration.initializer;
    }
  }
}

// Only route files get here, so the walk up to the nearest package.json stays uncached and
// never goes stale when packages move between scans.
function nearestPackageRoot(directory: string): string | undefined {
  for (let current = directory; ; current = path.dirname(current)) {
    if (fs.existsSync(path.join(current, 'package.json'))) return current;
    if (path.dirname(current) === current) return;
  }
}

// The file's path inside its own package, where Next resolves `app/`. Unlike the workspace-scoped
// path it never carries an enclosing package's folder name, so a monorepo's `apps/web/app` counts.
function packagePath(fileName: string): string {
  const resolved = path.resolve(fileName);
  const root = nearestPackageRoot(path.dirname(resolved));
  return normalizeSlashes(root ? path.relative(root, resolved) : path.basename(resolved));
}

// `export async function getServerSideProps() {}` or `export const getStaticProps = async () => {}`.
function* pagesDataFunctionBodies(sourceFile: SourceFile): Generator<{ name: string; body: Block }> {
  const exportedAsync = ts.ModifierFlags.Export | ts.ModifierFlags.Async;
  for (const statement of sourceFile.statements) {
    if (ts.isFunctionDeclaration(statement)) {
      const name = statement.name?.text;
      const isExportedAsync = (ts.getCombinedModifierFlags(statement) & exportedAsync) === exportedAsync;
      if (name && PAGES_DATA_FUNCTIONS.has(name) && isExportedAsync && statement.body)
        yield { name, body: statement.body };
      continue;
    }
    const isExported = (modifier: Node) => modifier.kind === ts.SyntaxKind.ExportKeyword;
    if (!ts.isVariableStatement(statement) || !statement.modifiers?.some(isExported)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (!ts.isIdentifier(declaration.name) || !PAGES_DATA_FUNCTIONS.has(declaration.name.text)) continue;
      const body = asyncArrowBody(declaration.initializer);
      if (body) yield { name: declaration.name.text, body };
    }
  }
}

// The server-side function bodies of a route file, with how a finding names each one.
function serverBodies(sourceFile: SourceFile): { label: string; body: Block }[] {
  const relative = packagePath(sourceFile.fileName);
  if (APP_ROUTER_FILE.test(relative)) {
    const body = defaultAsyncPageBody(sourceFile);
    return body ? [{ label: 'This Server Component', body }] : [];
  }
  if (!PAGES_ROUTER_FILE.test(relative)) return [];
  return Array.from(pagesDataFunctionBodies(sourceFile), ({ name, body }) => ({ label: `\`${name}\``, body }));
}

// An App Router page or layout without `'use client'` is a Server Component, so its imports never reach the browser.
function isNextServerComponentRoute(sourceFile: SourceFile): boolean {
  return (
    ROUTE_FILE_NAME.test(normalizeSlashes(sourceFile.fileName)) &&
    !hasUseClientDirective(sourceFile) &&
    APP_ROUTER_FILE.test(packagePath(sourceFile.fileName)) &&
    packageUsesNext(sourceFile.fileName)
  );
}

function checkNextPageFetches(sourceFile: SourceFile, context: PerformanceRuleContext): void {
  if (!ROUTE_FILE_NAME.test(normalizeSlashes(sourceFile.fileName)) || hasUseClientDirective(sourceFile)) return;
  const bodies = serverBodies(sourceFile);
  if (!bodies.length || !packageUsesNext(sourceFile.fileName)) return;
  const shape: FetchShape = {
    ruleId: 'next-server-fetch-waterfall',
    isFetch: (callee) => isUnshadowedGlobal(callee, 'fetch', context.checker),
    rootRelative: false,
  };
  for (const { label, body } of bodies) checkSequentialFetches(label, body, context, shape);
}

function checkSequentialFetches(
  label: string,
  body: Block,
  { checker, report }: PerformanceRuleContext,
  shape: FetchShape,
): void {
  let previous: FetchRead | undefined;
  for (const statement of body.statements) {
    if (previous && readsPreviousBody(statement, previous, checker)) continue;
    const read = awaitedGet(statement, body, shape, checker);
    if (read && previous && read.url !== previous.url)
      report(
        read.call,
        shape.ruleId,
        `${label} waits for one GET before starting another request with an independent URL.`,
        'Check ordering, abort and error-handling requirements before starting the requests concurrently.',
      );
    previous = read;
  }
}

export { checkNextPageFetches, checkSequentialFetches, isNextServerComponentRoute };
