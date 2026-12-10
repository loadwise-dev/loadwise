// Where a file sits in a Next.js app: an App Router page, the App Router root layout, a Pages Router
// page or one of the Pages Router document shells. The SEO rules only look at files Next serves as routes.
import fs from 'node:fs';
import path from 'node:path';
import { ts } from '../../engine/compiler.js';
import { unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import { packageUsesNext } from '../../../shared/analysis/execution-context.js';
import { normalizeSlashes } from '../../../shared/system/posix-path.js';
import type { Expression, FunctionLikeDeclaration, SourceFile } from 'typescript';

const APP_PAGE = /^((?:src\/)?app)\/(?:(.*)\/)?page\.[cm]?[jt]sx?$/i;
const APP_ROOT_LAYOUT = /^(?:src\/)?app\/layout\.[cm]?[jt]sx?$/i;
const PAGES_ROUTE = /^(?:src\/)?pages\/(.+)\.[cm]?[jt]sx?$/i;
const PAGES_SHELL = /^(?:src\/)?pages\/_(?:app|document)\.[cm]?[jt]sx?$/i;
// Private folders (`_components`), parallel slots (`@modal`) and intercepting routes (`(.)photo`)
// are not standalone URLs a crawler lands on.
const NON_ROUTE_SEGMENT = /^(?:_|@|\(\.)/;
// Signed-in or transactional areas, where server-rendered content does not matter for search.
const PRIVATE_SEGMENT =
  /^(?:admin|dashboard|account|accounts|settings|preferences|profile|me|login|logout|signin|sign-in|signup|sign-up|register|auth|checkout|cart|billing|internal|console|portal|studio|onboarding)$/i;

interface NextRoute {
  router: 'app' | 'pages';
  segments: string[];
  /** The absolute `app` directory, for App Router pages. */
  appDirectory?: string;
}

const packageRootByDirectory = new Map<string, string | undefined>();

function clearPackageRootCache(): void {
  packageRootByDirectory.clear();
  lastPackagePath = undefined;
}

function nearestPackageRoot(directory: string): string | undefined {
  if (packageRootByDirectory.has(directory)) return packageRootByDirectory.get(directory);
  const parent = path.dirname(directory);
  const root = fs.existsSync(path.join(directory, 'package.json'))
    ? directory
    : parent === directory
      ? undefined
      : nearestPackageRoot(parent);
  if (!packageRootByDirectory.size)
    queueMicrotask(() => {
      packageRootByDirectory.clear();
      lastPackagePath = undefined;
    });
  packageRootByDirectory.set(directory, root);
  return root;
}

// The file's path inside its own package, where Next resolves `app/` and `pages/`. Unlike the
// workspace-scoped path it never carries an enclosing package's folder name.
// Several route rules ask for the same file in a row, so the last answer is kept.
let lastPackagePath: { fileName: string; scoped: string } | undefined;

function packagePath(fileName: string): string {
  if (lastPackagePath?.fileName === fileName) return lastPackagePath.scoped;
  const resolved = path.resolve(fileName);
  const root = nearestPackageRoot(path.dirname(resolved));
  const scoped = normalizeSlashes(root ? path.relative(root, resolved) : path.basename(resolved));
  lastPackagePath = { fileName, scoped };
  return scoped;
}

function nextRoute(sourceFile: SourceFile): NextRoute | undefined {
  const scoped = packagePath(sourceFile.fileName);
  const appPage = APP_PAGE.exec(scoped);
  if (appPage) {
    const segments = (appPage[2] ?? '').split('/').filter(Boolean);
    if (segments.some((segment) => NON_ROUTE_SEGMENT.test(segment)) || !packageUsesNext(sourceFile.fileName)) return;
    const fileName = normalizeSlashes(path.resolve(sourceFile.fileName));
    const appDirectory = fileName.slice(0, fileName.length - scoped.length) + appPage[1];
    return { router: 'app', segments, appDirectory };
  }
  const pagesRoute = PAGES_ROUTE.exec(scoped);
  if (!pagesRoute) return;
  const segments = pagesRoute[1].split('/');
  if (segments[0] === 'api' || segments.some((segment) => segment.startsWith('_'))) return;
  if (!packageUsesNext(sourceFile.fileName)) return;
  return { router: 'pages', segments: segments.at(-1) === 'index' ? segments.slice(0, -1) : segments };
}

// Route groups such as `(dashboard)` count by their inner name.
function hasPrivateSegment(segments: readonly string[]): boolean {
  return segments.some((segment) => PRIVATE_SEGMENT.test(segment.replace(/^\((.*)\)$/, '$1')));
}

function isPrivateRoute(route: NextRoute): boolean {
  return hasPrivateSegment(route.segments);
}

// A package folder such as `apps/dashboard` or `packages/admin` is a signed-in app as a whole.
function inPrivatePackage(fileName: string): boolean {
  const root = nearestPackageRoot(path.dirname(path.resolve(fileName)));
  return root !== undefined && hasPrivateSegment([path.basename(root)]);
}

// The root layout and the Pages Router `_app`/`_document` wrap every route of the site.
function isSiteWideShell(sourceFile: SourceFile): boolean {
  const scoped = packagePath(sourceFile.fileName);
  return (APP_ROOT_LAYOUT.test(scoped) || PAGES_SHELL.test(scoped)) && packageUsesNext(sourceFile.fileName);
}

function functionWithBody(expression: Expression | undefined): FunctionLikeDeclaration | undefined {
  const target = unwrapExpression(expression);
  if (target && (ts.isArrowFunction(target) || ts.isFunctionExpression(target)) && target.body) return target;
}

function topLevelFunction(sourceFile: SourceFile, name: string): FunctionLikeDeclaration | undefined {
  for (const statement of sourceFile.statements) {
    if (ts.isFunctionDeclaration(statement) && statement.name?.text === name && statement.body) return statement;
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (ts.isIdentifier(declaration.name) && declaration.name.text === name)
        return functionWithBody(declaration.initializer);
    }
  }
}

// The component a route file default-exports: `export default function Page()`, an inline arrow,
// or a top-level function or const arrow named by `export default Page`.
function defaultExportedComponent(sourceFile: SourceFile): FunctionLikeDeclaration | undefined {
  for (const statement of sourceFile.statements) {
    if (ts.isFunctionDeclaration(statement)) {
      if (ts.getCombinedModifierFlags(statement) & ts.ModifierFlags.Default && statement.body) return statement;
      continue;
    }
    if (!ts.isExportAssignment(statement) || statement.isExportEquals) continue;
    const exported = unwrapExpression(statement.expression);
    return ts.isIdentifier(exported) ? topLevelFunction(sourceFile, exported.text) : functionWithBody(exported);
  }
}

export {
  clearPackageRootCache,
  defaultExportedComponent,
  hasPrivateSegment,
  inPrivatePackage,
  isPrivateRoute,
  isSiteWideShell,
  nearestPackageRoot,
  nextRoute,
  packagePath,
  topLevelFunction,
};
