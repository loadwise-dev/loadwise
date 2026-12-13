// next-missing-route-metadata: an App Router page whose own file and every layout above it (up to
// the `app` directory) set no title or description, so Next renders the route without a <title>.
// The page is read from its program SourceFile; layout files are parsed with the bundled compiler and
// read under it, so the same node checks serve both.
import fs from 'node:fs';
import path from 'node:path';
import * as bundled from 'typescript';
import type { FunctionLikeDeclaration, Node, SourceFile, VariableStatement } from 'typescript';
import { ts, withSyntax } from '../../../shared/analysis/compiler.js';
import { staticPropertyName, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import { hasUseClientDirective } from '../../../shared/analysis/execution-context.js';
import type { PerformanceRuleContext } from '../../../shared/types.js';
import { defaultExportedComponent, isPrivateRoute, nextRoute } from './next-routes.js';
import { robotsNoindex } from './sitewide-noindex.js';

const RULE_ID = 'next-missing-route-metadata';
const ROUTE_FILE_EXTENSIONS = ['tsx', 'ts', 'jsx', 'js', 'mts', 'mjs'];
const DOCUMENT_PROPERTIES = new Set(['title', 'description']);
// The route file names whose exports or markup describe a segment's document head.
const HEAD_FILE_NAMES = ['layout', 'head'];

// Whether a directory's layout or head file describes the document, for the current scan. Pages share
// their ancestors' answers; the map empties after the scan's synchronous pass so edits are seen next scan.
const segmentDescribedByDirectory = new Map<string, boolean>();

function scriptKind(fileName: string): bundled.ScriptKind {
  if (/\.tsx$/i.test(fileName)) return bundled.ScriptKind.TSX;
  if (/\.[cm]?ts$/i.test(fileName)) return bundled.ScriptKind.TS;
  return bundled.ScriptKind.JSX;
}

function exportedDeclarations(sourceFile: SourceFile): Map<string, Node> | undefined {
  const exported = new Map<string, Node>();
  for (const statement of sourceFile.statements) {
    const isExported = ts.canHaveModifiers(statement)
      ? ts.getModifiers(statement)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)
      : false;
    if (ts.isExportDeclaration(statement)) {
      // `export * from` can forward metadata this file never names.
      if (!statement.exportClause || !ts.isNamedExports(statement.exportClause)) return;
      for (const specifier of statement.exportClause.elements) exported.set(specifier.name.text, specifier);
    } else if (isExported && ts.isFunctionDeclaration(statement) && statement.name) {
      exported.set(statement.name.text, statement);
    } else if (isExported && ts.isVariableStatement(statement)) {
      addExportedVariables(statement, exported);
    }
  }
  return exported;
}

function addExportedVariables(statement: VariableStatement, exported: Map<string, Node>): void {
  for (const declaration of statement.declarationList.declarations) {
    if (ts.isIdentifier(declaration.name)) exported.set(declaration.name.text, declaration);
  }
}

// A metadata object literal names a title or description, or marks the route noindex so it never
// shows in search results; anything else (a spread, a call, an imported constant) is treated as
// describing the document.
function metadataDescribes(declaration: Node): boolean {
  if (!ts.isVariableDeclaration(declaration) || !declaration.initializer) return true;
  const value = unwrapExpression(declaration.initializer);
  if (!ts.isObjectLiteralExpression(value)) return true;
  return value.properties.some(
    (property) =>
      ts.isSpreadAssignment(property) ||
      (property.name !== undefined &&
        (ts.isIdentifier(property.name) || ts.isStringLiteral(property.name)) &&
        DOCUMENT_PROPERTIES.has(property.name.text)) ||
      (ts.isPropertyAssignment(property) &&
        staticPropertyName(property.name) === 'robots' &&
        robotsNoindex(unwrapExpression(property.initializer))),
  );
}

// A `<title>` inside an inline `<svg>` names the graphic, such as a logo, not the document.
function rendersTitleElement(sourceFile: SourceFile): boolean {
  let found = false;
  (function walk(node: Node): void {
    if (found) return;
    const tag = ts.isJsxElement(node)
      ? node.openingElement.tagName
      : ts.isJsxSelfClosingElement(node)
        ? node.tagName
        : undefined;
    const tagName = tag && ts.isIdentifier(tag) ? tag.text : undefined;
    if (tagName === 'title') found = true;
    else if (tagName !== 'svg') ts.forEachChild(node, walk);
  })(sourceFile);
  return found;
}

function describesDocument(sourceFile: SourceFile): boolean {
  const exported = exportedDeclarations(sourceFile);
  if (!exported || exported.has('generateMetadata')) return true;
  const metadata = exported.get('metadata');
  if (metadata && metadataDescribes(metadata)) return true;
  return rendersTitleElement(sourceFile);
}

function headFileDescribes(fileName: string): boolean {
  let text: string;
  try {
    text = fs.readFileSync(fileName, 'utf8');
  } catch {
    return false;
  }
  const sourceFile = bundled.createSourceFile(fileName, text, bundled.ScriptTarget.Latest, true, scriptKind(fileName));
  return withSyntax(bundled, () => describesDocument(sourceFile));
}

function segmentDescribed(directory: string): boolean {
  const cached = segmentDescribedByDirectory.get(directory);
  if (cached !== undefined) return cached;
  if (!segmentDescribedByDirectory.size) queueMicrotask(() => segmentDescribedByDirectory.clear());
  const described = HEAD_FILE_NAMES.some((name) =>
    ROUTE_FILE_EXTENSIONS.some((extension) => headFileDescribes(path.join(directory, `${name}.${extension}`))),
  );
  segmentDescribedByDirectory.set(directory, described);
  return described;
}

// A redirect-only page (`redirect('/pricing')`) serves no document of its own.
function rendersJsx(component: FunctionLikeDeclaration): boolean {
  let found = false;
  (function walk(node: Node): void {
    if (found) return;
    if (ts.isJsxElement(node) || ts.isJsxSelfClosingElement(node) || ts.isJsxFragment(node)) found = true;
    else ts.forEachChild(node, walk);
  })(component);
  return found;
}

function checkRouteMetadata(sourceFile: SourceFile, { report }: PerformanceRuleContext): void {
  const route = nextRoute(sourceFile);
  if (route?.router !== 'app' || !route.appDirectory || isPrivateRoute(route)) return;
  const component = defaultExportedComponent(sourceFile);
  if (!component || !rendersJsx(component) || describesDocument(sourceFile)) return;
  let directory = path.dirname(path.resolve(sourceFile.fileName));
  const appDirectory = path.resolve(route.appDirectory);
  for (;;) {
    if (segmentDescribed(directory)) return;
    if (directory === appDirectory) break;
    const parent = path.dirname(directory);
    if (parent === directory) return;
    directory = parent;
  }
  // Next rejects `metadata` exports from a Client Component, so a 'use client' page needs a layout.
  const advice = hasUseClientDirective(sourceFile)
    ? 'This page is a Client Component, which cannot export `metadata`: add a `layout` next to it that exports `metadata` (or `generateMetadata`) with a `title` and `description`, or set a `title.template` in the root layout.'
    : 'Export `metadata` (or `generateMetadata`) with a `title` and `description` here, or a `title.template` in the root layout.';
  report(
    component.name ?? component,
    RULE_ID,
    `This App Router page and every layout above it set no \`metadata\` or \`generateMetadata\` title or description, so the route is served without a <title> and search results fall back to text Google picks from the page. ${advice}`,
  );
}

export { checkRouteMetadata };
