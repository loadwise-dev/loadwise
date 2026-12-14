// cookie-missing-security-flags: the cookie writers of Next.js, SvelteKit, Hono, h3/Nuxt and
// Remix/React Router. Each framework's own defaults decide which flags count as missing, and each
// writer needs import, type or file-route evidence, because `.cookies.set` and `setCookie` are
// shared names.
import { ts } from '../../shared/analysis/compiler.js';
import { declaredTypeImport, importedFrom } from '../bindings.js';
import { unwrap, unwrapAwaited, objectLiteralOf, findProperty, isFullyLiteral } from './literals.js';
import type { CallExpression, Expression, Identifier, Node, SourceFile } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

interface CookieDefaults {
  httpOnlyDefault: boolean;
  secureDefault?: boolean;
  // Set whatever the options say, as Hono does for prefixed cookies.
  secureForced?: boolean;
  // An explicit `undefined` option restores the default instead of dropping the attribute.
  undefinedKeepsDefault?: boolean;
  sameSiteDefault?: boolean;
}

// One cookie a framework call writes: its name, value and options expressions, and that framework's
// defaults.
interface CookieWrite {
  node: Node;
  name: Expression | undefined;
  value: Expression | undefined;
  options: Expression | undefined;
  defaults: CookieDefaults;
  // A session storage cookie carries the session whatever it is called.
  alwaysSensitive?: boolean;
}

const koaDefaults: CookieDefaults = { httpOnlyDefault: true };
const noDefaults: CookieDefaults = { httpOnlyDefault: false };
// SvelteKit `cookies.set` defaults to httpOnly, secure (outside localhost) and sameSite=lax.
const svelteKitDefaults: CookieDefaults = { httpOnlyDefault: true, secureDefault: true, sameSiteDefault: true };
// Remix and React Router `createCookie` default to sameSite=lax only.
const remixDefaults: CookieDefaults = { httpOnlyDefault: false, sameSiteDefault: true };

const svelteKitServerFile = /(?:^|[\\/])(?:\+server|\+page\.server|\+layout\.server|hooks\.server)\.[cm]?[jt]s$/;
const nuxtServerFile = /(?:^|[\\/])server[\\/](?:api|routes|middleware)[\\/]/;
const h3Modules = new Set(['h3', 'nitropack', 'nitropack/runtime', '#imports']);
const remixModules = new Set([
  '@remix-run/node',
  '@remix-run/cloudflare',
  '@remix-run/deno',
  '@remix-run/server-runtime',
  '@vercel/remix',
  'react-router',
  '@react-router/node',
  '@react-router/cloudflare',
]);
const remixSessionStorages = new Set([
  'createCookieSessionStorage',
  'createSessionStorage',
  'createMemorySessionStorage',
  'createFileSessionStorage',
  'createWorkersKVSessionStorage',
]);
// Hono forces secure on `__Secure-` and `__Host-` cookies.
const honoSecurePrefixes = new Set(['secure', 'host']);
const maxAliasDepth = 3;

function isSvelteKitServerFile(sourceFile: SourceFile) {
  return svelteKitServerFile.test(sourceFile.fileName);
}

// The identifier a call or member chain starts from: `NextResponse` in `NextResponse.next().cookies`.
function chainRootIdentifier(expression: Expression): Identifier | undefined {
  let node = unwrapAwaited(expression);
  while (node && (ts.isPropertyAccessExpression(node) || ts.isCallExpression(node) || ts.isNewExpression(node)))
    node = unwrapAwaited(node.expression);
  return node && ts.isIdentifier(node) ? node : undefined;
}

// Only a `const` is followed: a reassigned binding may hold something else at the call.
function constantInitializer(identifier: Identifier, context: SecurityRuleContext) {
  const declaration = context.checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)
  )
    return;
  return unwrap(declaration.initializer);
}

// 'NextResponse' or 'NextRequest' when the value comes from `next/server`: `NextResponse.next()`, a
// variable it initialises, or a parameter annotated with the type.
function nextServerExport(expression: Expression, context: SecurityRuleContext, depth = 0): string | undefined {
  const root = chainRootIdentifier(expression);
  if (!root || depth > maxAliasDepth) return;
  const binding = importedFrom(root, context.checker) ?? declaredTypeImport(root, context.checker);
  if (binding) return binding.module === 'next/server' ? binding.exported : undefined;
  const initializer = constantInitializer(root, context);
  return initializer && nextServerExport(initializer, context, depth + 1);
}

// `cookies()` from `next/headers`, awaited or not, or a variable holding it.
function isNextCookieStore(expression: Expression, context: SecurityRuleContext, depth = 0): boolean {
  const node = unwrapAwaited(expression);
  if (!node || depth > maxAliasDepth) return false;
  if (ts.isIdentifier(node)) {
    const initializer = constantInitializer(node, context);
    return Boolean(initializer && isNextCookieStore(initializer, context, depth + 1));
  }
  if (!ts.isCallExpression(node)) return false;
  const binding = importedFrom(unwrap(node.expression), context.checker);
  return binding?.module === 'next/headers' && binding.exported === 'cookies';
}

function isSvelteKitImport(expression: Expression, exported: string, context: SecurityRuleContext) {
  const binding = declaredTypeImport(expression, context.checker);
  return binding?.module === '@sveltejs/kit' && binding.exported === exported;
}

// `cookies` destructured from the event parameter of a SvelteKit server route, or annotated with
// the kit's `Cookies` type.
function isSvelteKitCookies(expression: Expression, context: SecurityRuleContext) {
  if (!ts.isIdentifier(expression)) return false;
  if (isSvelteKitImport(expression, 'Cookies', context)) return true;
  if (!isSvelteKitServerFile(context.sourceFile)) return false;
  const declaration = context.checker.getSymbolAtLocation(expression)?.valueDeclaration;
  return Boolean(
    declaration &&
    ts.isBindingElement(declaration) &&
    ts.isObjectBindingPattern(declaration.parent) &&
    ts.isParameter(declaration.parent.parent),
  );
}

// The defaults of the cookie store a `.set(...)` call writes to, or undefined when it is not a
// known cookie store. `ctx.cookies.set` keeps Koa's defaults unless the owner is proven to be Next
// or SvelteKit.
function cookieStoreDefaults(receiver: Expression, context: SecurityRuleContext): CookieDefaults | undefined {
  const node = unwrapAwaited(receiver);
  if (ts.isPropertyAccessExpression(node) && node.name.text === 'cookies') {
    const owner = nextServerExport(node.expression, context);
    if (owner === 'NextResponse') return noDefaults;
    // Request cookies are forwarded to the route, never sent to the browser.
    if (owner === 'NextRequest') return;
    const svelteKit =
      isSvelteKitServerFile(context.sourceFile) || isSvelteKitImport(node.expression, 'RequestEvent', context);
    return svelteKit ? svelteKitDefaults : koaDefaults;
  }
  if (isNextCookieStore(node, context)) return noDefaults;
  if (isSvelteKitCookies(node, context)) return svelteKitDefaults;
}

// Next's `cookies.set({ name, value, httpOnly, ... })` states the cookie in one object.
function objectFormWrite(call: CallExpression, context: SecurityRuleContext): CookieWrite | undefined {
  const callee = unwrap(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'set' || call.arguments.length !== 1) return;
  const options = objectLiteralOf(call.arguments[0], context.checker);
  const name = options && findProperty(options, 'name')?.value;
  if (!name) return;
  const defaults = cookieStoreDefaults(callee.expression, context);
  if (!defaults) return;
  return { node: callee.name, name, value: findProperty(options, 'value')?.value, options, defaults };
}

// Nuxt auto-imports h3's helpers into server routes, so an unimported call there is h3's unless the
// file declares the name itself.
function isNuxtAutoImport(callee: Identifier, context: SecurityRuleContext) {
  if (!nuxtServerFile.test(context.sourceFile.fileName)) return false;
  const declarations = context.checker.getSymbolAtLocation(callee)?.declarations ?? [];
  return declarations.every((declaration) => declaration.getSourceFile().isDeclarationFile);
}

// Hono `setCookie(c, name, value, opts)` and `setSignedCookie(c, name, value, secret, opts)`; h3
// `setCookie(event, name, value, opts)`. Neither sets a security flag by default; Hono's `prefix`
// option forces secure.
function setCookieWrite(
  call: CallExpression,
  callee: Identifier,
  exported: string,
  module: string | undefined,
  context: SecurityRuleContext,
): CookieWrite | undefined {
  const hono = module === 'hono/cookie';
  const h3 = module ? h3Modules.has(module) : isNuxtAutoImport(callee, context);
  const signed = exported === 'setSignedCookie';
  if (!hono && !(h3 && !signed)) return;
  const [, name, value] = call.arguments;
  const options = call.arguments[signed ? 4 : 3];
  const literal = objectLiteralOf(options, context.checker);
  const prefix = hono && literal ? unwrap(findProperty(literal, 'prefix')?.value) : undefined;
  // `prefix: COOKIE_PREFIX` with `const COOKIE_PREFIX = 'host'` forces secure too.
  const prefixValue = prefix && ts.isIdentifier(prefix) ? constantInitializer(prefix, context) : prefix;
  const prefixed = prefixValue && ts.isStringLiteralLike(prefixValue) && honoSecurePrefixes.has(prefixValue.text);
  const defaults = prefixed ? { ...noDefaults, secureForced: true } : noDefaults;
  return { node: callee, name, value, options, defaults };
}

// Remix/React Router `createCookie(name, opts)` and the session storages' `{ cookie: opts }`.
function remixWrite(
  call: CallExpression,
  callee: Identifier,
  exported: string,
  context: SecurityRuleContext,
): CookieWrite | undefined {
  if (exported === 'createCookie') {
    const [name, options] = call.arguments;
    return name && { node: callee, name, value: undefined, options, defaults: remixDefaults };
  }
  const storageOptions = objectLiteralOf(call.arguments[0], context.checker);
  // Storage options that cannot be read statically may carry any cookie flags.
  if (call.arguments[0] && (!storageOptions || !isFullyLiteral(storageOptions))) return;
  const cookie = storageOptions && findProperty(storageOptions, 'cookie');
  const options = cookie && objectLiteralOf(cookie.value, context.checker);
  // A storage given a `createCookie` result is checked at that call.
  if (cookie && !options) return;
  return {
    node: cookie?.property ?? callee,
    name: options && findProperty(options, 'name')?.value,
    value: undefined,
    options,
    defaults: remixDefaults,
    alwaysSensitive: true,
  };
}

function frameworkCookieWrite(call: CallExpression, context: SecurityRuleContext): CookieWrite | undefined {
  const callee = unwrap(call.expression);
  if (
    ts.isPropertyAccessExpression(callee) &&
    ts.isIdentifier(callee.name) &&
    (callee.name.text === 'setCookie' || callee.name.text === 'setSignedCookie')
  ) {
    const namespace = importedFrom(unwrap(callee.expression), context.checker);
    if (namespace?.exported === '*')
      return setCookieWrite(call, callee.name, callee.name.text, namespace.module, context);
  }
  if (!ts.isIdentifier(callee)) return objectFormWrite(call, context);
  const binding = importedFrom(callee, context.checker);
  const exported = binding?.exported ?? callee.text;
  if (exported === 'setCookie' || exported === 'setSignedCookie')
    return setCookieWrite(call, callee, exported, binding?.module, context);
  if (!binding || !remixModules.has(binding.module)) return;
  if (exported === 'createCookie' || remixSessionStorages.has(exported))
    return remixWrite(call, callee, exported, context);
}

export { cookieStoreDefaults, frameworkCookieWrite };
export type { CookieDefaults, CookieWrite };
