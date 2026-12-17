// Paths of `app.use(path, ...)` mounts and path-scoped rate limiters, and whether a limiter's prefix covers a route.
import { ts } from '../../shared/analysis/compiler.js';
import { unwrap } from '../exposure/literals.js';
import type { CallExpression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const wholeApplicationPaths = new Set(['/', '*', '/*']);

// A mount path computed at run time: no path-scoped limiter is known to cover the routes below it. A limiter on a
// literal path such as `app.use('/health', limiter)` limits only that path, so it cannot stand in for the whole app.
const dynamicPath = '\0dynamic';

// The path of `app.use(path, ...)`: its text when it is a literal or a string constant, dynamicPath when it is
// another string, and undefined without a path or for one that covers the whole application.
function usePathOf(call: CallExpression, checker: CheckerAdapter) {
  const first = unwrap(call.arguments[0]);
  if (!first || call.arguments.length < 2) return undefined;
  const known = (text: string) => (wholeApplicationPaths.has(text) ? undefined : text);
  if (ts.isStringLiteralLike(first)) return known(first.text);
  if (ts.isTemplateExpression(first)) return dynamicPath;
  if (ts.isBinaryExpression(first) && first.operatorToken.kind === ts.SyntaxKind.PlusToken) return dynamicPath;
  const type = checker.getTypeAtLocation(first);
  if (type.flags & ts.TypeFlags.StringLiteral && typeof type.value === 'string') return known(type.value);
  return type.flags & ts.TypeFlags.StringLike ? dynamicPath : undefined;
}

// A limiter on `/api/auth` covers `/api/auth` and every path below it, not `/api/authors`.
function prefixCovers(prefix: string, path: string) {
  const base = prefix.endsWith('/') ? prefix.slice(0, -1) : prefix;
  return path === base || path.startsWith(base + '/');
}

// A path-scoped limiter on an app or router covers the route path, given relative to that app or router.
function prefixLimited(prefix: string, path: string) {
  return !path.includes(dynamicPath) && prefixCovers(prefix, path);
}

function joinedPath(mountPath: string, path: string) {
  if (!mountPath) return path;
  if (!path) return mountPath;
  return mountPath.replace(/\/$/, '') + '/' + path.replace(/^\//, '');
}

export { dynamicPath, joinedPath, prefixLimited, usePathOf };
