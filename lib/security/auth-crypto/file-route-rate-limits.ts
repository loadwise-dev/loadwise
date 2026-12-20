// auth-route-without-rate-limit for file-routed frameworks: the route is the file's location, not a
// registration call. Next route handlers, pages API routes and server actions, Remix and React
// Router actions, SvelteKit endpoints and form actions, and Nuxt server routes.
import { ts } from '../../shared/analysis/compiler.js';
import { unwrap } from '../exposure/literals.js';
import {
  callsLimiter,
  directAuthPath,
  isRegisteredTest,
  reportUnlimited,
  scopedPath,
  standaloneTokenPath,
  tokenExchangeReasonFor,
} from './rate-limits.js';
import type { Node, SourceFile, Statement, SyntaxKind } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

// A handler and the node a finding sits on (its exported name).
interface RouteHandler {
  at: Node;
  handler: Node;
  // The file-routed path, when the route is named by its location.
  routePath?: string;
}

const writeMethods = new Set(['POST', 'PUT']);
const actionExport = new Set(['action']);
const nextRoute = /(?:^|\/)app\/((?:.*\/)?)route\.[cm]?[jt]sx?$/;
const nextPagesApi = /(?:^|\/)pages\/api\/(.+)\.[cm]?[jt]sx?$/;
const remixRoute = /(?:^|\/)app\/routes\/(.+)\.[cm]?[jt]sx?$/;
const svelteKitEndpoint = /(?:^|\/)src\/routes\/((?:.*\/)?)\+server\.[cm]?[jt]s$/;
const svelteKitPage = /(?:^|\/)src\/routes\/((?:.*\/)?)\+page\.server\.[cm]?[jt]s$/;
const nuxtRoute = /(?:^|\/)server\/(?:api|routes)\/(.+?)(?:\.(get|post|put|patch|delete|head|options))?\.[cm]?[jt]s$/;
const nuxtWriteMethods = new Set(['post', 'put']);
// `[...nextauth]` and other catch-all routes belong to an auth library's handler.
const catchAllSegment = /\[\[?\.\.\./;
// Auth libraries and hosted identity services own the credential check and its rate limit.
const authLibrary =
  /^(?:next-auth|better-auth|firebase|firebase-admin|@sidebase\/nuxt-auth)(?:\/|$)|^@(?:auth|clerk|supabase|kinde-oss|workos-inc)\//;
// Server action and form action names, in kebab case: `login`, `signIn`, `handleSignUp`,
// `resetPasswordAction`, `loginWithPassword`.
const credentialAction =
  /^(?:handle-|submit-|do-)?(?:log-?in|sign-?in|sign-?up|register|forgot-?password|reset-?password|request-?password-?reset|verify-?otp|verify-?code)(?:-(?:user|account|action|form|with-\w+))*$/;

// `[token]`, `[teamId]` and `:id` segments are values in the URL, not credential endpoint names.
const twoFactorAfterSegment = /\]\/(?:2fa|mfa|otp)\/?$/i;

// A `[` up to the first `]` after it. Plain string search keeps a run of unclosed `[` linear.
function replaceDynamicSegments(routePath: string): string {
  let result = '';
  let position = 0;
  for (let open = routePath.indexOf('['); open >= 0; open = routePath.indexOf('[', position)) {
    const close = routePath.indexOf(']', open + 1);
    if (close < 0) break;
    result += routePath.slice(position, open) + '-';
    position = close + 1;
  }
  return result + routePath.slice(position);
}

// Whether the path ends in a `[...]` segment followed by a two-factor segment.
function endsWithDynamicBeforeTwoFactor(routePath: string): boolean {
  const close = twoFactorAfterSegment.exec(routePath)?.index;
  return close !== undefined && routePath.lastIndexOf('[', close) > routePath.lastIndexOf(']', close - 1);
}
const twoFactorSegment = /(?<![a-z])(?:2fa|mfa|otp)(?![a-z])/i;
const twoFactorManagement =
  /(?<![a-z])(?:2fa|mfa|otp)\/(?:setup|initiate|cancel|enroll|enable|disable|generate)(?![a-z])/i;
const bearerTokenReason =
  'The credential word is only a dynamic path segment, so the URL carries a token rather than accepting a password or code; confirm the token is unguessable and single-purpose.';
const twoFactorManagementReason =
  'This looks like a two-factor management route (setup or a per-resource setting) rather than a code verification; confirm it requires an authenticated session.';

// Weaker evidence than a proof that the route is not a credential check, so it only explains.
function pathContextReason(routePath: string) {
  const withoutDynamic = replaceDynamicSegments(routePath);
  if (!isCredentialPath(withoutDynamic)) return bearerTokenReason;
  const lastDynamicBeforeTwoFactor = endsWithDynamicBeforeTwoFactor(routePath);
  if (twoFactorSegment.test(routePath) && (twoFactorManagement.test(routePath) || lastDynamicBeforeTwoFactor))
    return twoFactorManagementReason;
}

function isCredentialPath(routePath: string) {
  return !catchAllSegment.test(routePath) && (directAuthPath.test(routePath) || standaloneTokenPath.test(routePath));
}

function isCredentialAction(name: string) {
  return credentialAction.test(name.replaceAll(/([a-z0-9])([A-Z])/g, '$1-$2').toLowerCase());
}

function hasModifier(node: Node, kind: SyntaxKind) {
  return ts.canHaveModifiers(node) && Boolean(ts.getModifiers(node)?.some((modifier) => modifier.kind === kind));
}

function importsAuthLibrary(source: SourceFile) {
  return source.statements.some(
    (statement) =>
      ts.isImportDeclaration(statement) &&
      ts.isStringLiteral(statement.moduleSpecifier) &&
      authLibrary.test(statement.moduleSpecifier.text),
  );
}

// `export async function POST`, `export const POST = ...`, by exported name.
function namedExports(source: SourceFile, names: ReadonlySet<string>): RouteHandler[] {
  const handlers: RouteHandler[] = [];
  for (const statement of source.statements) {
    if (!hasModifier(statement, ts.SyntaxKind.ExportKeyword)) continue;
    if (ts.isFunctionDeclaration(statement) && statement.name && names.has(statement.name.text))
      handlers.push({ at: statement.name, handler: statement });
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (ts.isIdentifier(declaration.name) && names.has(declaration.name.text))
        handlers.push({ at: declaration.name, handler: declaration });
    }
  }
  return handlers;
}

// `export default function handler(...)` and `export default defineEventHandler(...)`.
function defaultExport(source: SourceFile): RouteHandler[] {
  for (const statement of source.statements) {
    if (ts.isExportAssignment(statement) && !statement.isExportEquals)
      return [{ at: statement.expression, handler: statement.expression }];
    if (
      ts.isFunctionDeclaration(statement) &&
      hasModifier(statement, ts.SyntaxKind.ExportKeyword) &&
      hasModifier(statement, ts.SyntaxKind.DefaultKeyword)
    )
      return [{ at: statement.name ?? statement, handler: statement }];
  }
  return [];
}

function hasUseServer(statements: readonly Statement[]) {
  for (const statement of statements) {
    if (!ts.isExpressionStatement(statement) || !ts.isStringLiteral(statement.expression)) return false;
    if (statement.expression.text === 'use server') return true;
  }
  return false;
}

// Server actions named like a credential step: exports of a 'use server' file, and functions whose
// own body starts with 'use server'.
function serverActions(source: SourceFile): RouteHandler[] {
  if (!source.text.includes('use server')) return [];
  const fileActions = hasUseServer(source.statements);
  const handlers: RouteHandler[] = [];
  (function visit(node: Node): void {
    const named = ts.isFunctionDeclaration(node) ? node.name : undefined;
    const variable = (ts.isArrowFunction(node) || ts.isFunctionExpression(node)) && node.parent;
    const name = named ?? (variable && ts.isVariableDeclaration(variable) ? variable.name : undefined);
    if (name && ts.isIdentifier(name) && isCredentialAction(name.text) && isServerAction(node, fileActions))
      handlers.push({ at: name, handler: node });
    ts.forEachChild(node, visit);
  })(source);
  return handlers;
}

function isServerAction(fn: Node, fileActions: boolean) {
  if (!ts.isFunctionLike(fn) || !('body' in fn) || !fn.body) return false;
  if (ts.isBlock(fn.body) && hasUseServer(fn.body.statements)) return true;
  if (!fileActions || !hasModifier(fn, ts.SyntaxKind.AsyncKeyword)) return false;
  if (ts.isFunctionDeclaration(fn)) return hasModifier(fn, ts.SyntaxKind.ExportKeyword);
  const statement = fn.parent?.parent?.parent;
  return Boolean(statement && ts.isVariableStatement(statement) && hasModifier(statement, ts.SyntaxKind.ExportKeyword));
}

// SvelteKit `export const actions = { login: ..., default: ... }`: every action of a credential
// page, and credential-named actions of any page.
function svelteKitActions(source: SourceFile, pageIsCredential: boolean): RouteHandler[] {
  const handlers: RouteHandler[] = [];
  for (const { at, handler } of namedExports(source, new Set(['actions']))) {
    const object = ts.isVariableDeclaration(handler) && unwrap(handler.initializer);
    if (!object || !ts.isObjectLiteralExpression(object)) {
      if (pageIsCredential) handlers.push({ at, handler });
      continue;
    }
    for (const property of object.properties) {
      const name = property.name;
      if (!name || !(ts.isIdentifier(name) || ts.isStringLiteral(name))) continue;
      if (pageIsCredential || isCredentialAction(name.text)) handlers.push({ at: name, handler: property });
    }
  }
  return handlers;
}

function routeHandlers(source: SourceFile, path: string): RouteHandler[] {
  const handlers = serverActions(source);
  const next = nextRoute.exec(path);
  if (next && isCredentialPath(next[1]))
    handlers.push(...namedExports(source, writeMethods).map((route) => ({ ...route, routePath: next[1] })));
  const pages = nextPagesApi.exec(path);
  if (pages && isCredentialPath(pages[1]))
    handlers.push(...defaultExport(source).map((route) => ({ ...route, routePath: pages[1] })));
  const remix = remixRoute.exec(path);
  if (remix && isCredentialPath(remix[1].replaceAll('.', '/')))
    handlers.push(...namedExports(source, actionExport).map((route) => ({ ...route, routePath: remix[1] })));
  const endpoint = svelteKitEndpoint.exec(path);
  if (endpoint && isCredentialPath(endpoint[1]))
    handlers.push(...namedExports(source, writeMethods).map((route) => ({ ...route, routePath: endpoint[1] })));
  const page = svelteKitPage.exec(path);
  if (page && !catchAllSegment.test(page[1])) handlers.push(...svelteKitActions(source, isCredentialPath(page[1])));
  const nuxt = nuxtRoute.exec(path);
  if (nuxt && (!nuxt[2] || nuxtWriteMethods.has(nuxt[2])) && isCredentialPath(nuxt[1]))
    handlers.push(...defaultExport(source));
  return handlers;
}

// `export default handler` and `export const POST = handler`: the handler declared elsewhere in the
// file.
function referencedHandler(handler: Node, context: SecurityRuleContext) {
  const value = ts.isVariableDeclaration(handler) ? handler.initializer : handler;
  if (!value || !ts.isIdentifier(value)) return;
  return context.checker.getSymbolAtLocation(value)?.valueDeclaration;
}

function isLimited(handler: Node, context: SecurityRuleContext) {
  if (callsLimiter(handler, context)) return true;
  const referenced = referencedHandler(handler, context);
  return Boolean(referenced && callsLimiter(referenced, context));
}

function checkFileRoutes(source: Node, context: SecurityRuleContext) {
  if (!ts.isSourceFile(source) || source.isDeclarationFile || isRegisteredTest(source)) return;
  const handlers = routeHandlers(source, scopedPath(source));
  if (!handlers.length || importsAuthLibrary(source)) return;
  for (const { at, handler, routePath } of handlers) {
    if (isLimited(handler, context)) continue;
    const routeNodes = [handler, referencedHandler(handler, context)].filter(
      (node): node is Node => node !== undefined,
    );
    reportUnlimited(at, context, {
      frameworkRoute: true,
      pathReason:
        routePath &&
        (pathContextReason(routePath) ?? tokenExchangeReasonFor(replaceDynamicSegments(routePath), routeNodes)),
      handlers: routeNodes,
    });
  }
}

export {
  checkFileRoutes,
  defaultExport,
  hasUseServer,
  namedExports,
  nextPagesApi,
  nextRoute,
  nuxtRoute,
  remixRoute,
  svelteKitEndpoint,
};
