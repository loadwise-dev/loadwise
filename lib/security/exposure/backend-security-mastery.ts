// express-missing-helmet: Express, NestJS, Fastify, Koa or Hono (on Node) server app without security
// header middleware. A hardcoded JWT fallback secret (`process.env.X || 'literal'`) is covered by
// hardcoded-secret in auth-crypto/secrets.cjs.
import { workspaceScopedPath } from '../../shared/analysis/execution-context.js';
import { testRelativePath } from '../../performance/request/node-fs-context.js';
import { startedServerFramework } from '../../performance/request/server-app-start.js';
import type { ServerFramework } from '../../performance/request/server-app-start.js';
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import type { CallExpression, Node, SourceFile } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { isTestSource } from '../file-context.js';
import { packageRootOf, projectSourcesMatching } from './program-text.js';

const RULE_ID = 'express-missing-helmet';
const HEADER_MIDDLEWARE_PATTERN =
  /['"](?:helmet|@fastify\/helmet|fastify-helmet|koa-helmet|lusca|hono\/secure-headers)(?:\/[^'"]*)?['"]/;
// Headers set by hand count as handled; the usual pair that helmet exists to provide.
const MANUAL_HEADER_PATTERN = /x-content-type-options|strict-transport-security/i;
const registeredTestSource =
  /(?:(?:^|\/)(?:__tests__|__fixtures__|__mocks__|e2e|playwright|cypress)\/)|(?:\.(?:test|spec|e2e|e2e-spec|itest|e2e-test)\.[cm]?[jt]sx?$)/;
const CONTEXTUAL_REASON =
  'Reverse proxies and CDNs (Nginx, Cloudflare, ALB) often set security headers outside Node; dismiss if headers are handled at the edge.';
const HEADER_DEFAULTS = '`Strict-Transport-Security`, `X-Content-Type-Options`, `X-Frame-Options` and other defaults';
const EXPRESS_MESSAGE = `This server app starts without \`helmet\` security headers middleware. Add \`app.use(helmet())\` to set ${HEADER_DEFAULTS} (or set them at your reverse proxy).`;
const FASTIFY_MESSAGE = `This Fastify server starts without security headers middleware. Register \`@fastify/helmet\` (\`app.register(helmet)\`) to set ${HEADER_DEFAULTS} (or set them at your reverse proxy).`;
const MESSAGES: Record<ServerFramework, string> = {
  express: EXPRESS_MESSAGE,
  nest: EXPRESS_MESSAGE,
  'nest-fastify': FASTIFY_MESSAGE,
  fastify: FASTIFY_MESSAGE,
  koa: `This Koa server starts without security headers middleware. Add \`app.use(helmet())\` from \`koa-helmet\` to set ${HEADER_DEFAULTS} (or set them at your reverse proxy).`,
  hono: `This Hono server starts without security headers middleware. Add \`app.use(secureHeaders())\` from \`hono/secure-headers\` to set ${HEADER_DEFAULTS} (or set them at your reverse proxy).`,
};

// A server may register shared middleware exported by another workspace package.
function registeredHeaderMiddleware(call: CallExpression, context: SecurityRuleContext, sources: Set<SourceFile>) {
  if (!ts.isPropertyAccessExpression(call.expression) || !ts.isIdentifier(call.expression.expression)) return false;
  const server = context.checker.getSymbolAtLocation(call.expression.expression);
  if (!server) return false;
  function visit(node: Node): boolean {
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      ['use', 'register'].includes(node.expression.name.text) &&
      context.checker.getSymbolAtLocation(node.expression.expression) === server
    ) {
      for (const argument of node.arguments) {
        const reference = ts.isCallExpression(argument) ? argument.expression : argument;
        if (!ts.isIdentifier(reference)) continue;
        const symbol = context.checker.getSymbolAtLocation(reference);
        if (!symbol || !hasBitFlag(symbol.flags, ts.SymbolFlags.Alias)) continue;
        const target = context.checker.getAliasedSymbol(symbol);
        if (target.declarations?.some((declaration) => sources.has(declaration.getSourceFile()))) return true;
      }
    }
    return ts.forEachChild(node, (child) => visit(child) || undefined) ?? false;
  }
  return visit(context.sourceFile);
}

// Header middleware or hand-set headers in a non-test source of the server's own package: another
// service of a monorepo, or a test that imports helmet, says nothing about this server.
function packageHandlesSecurityHeaders(call: CallExpression, context: SecurityRuleContext) {
  const { program, sourceFile } = context;
  const serverPackage = packageRootOf(program, sourceFile.fileName);
  const shared = new Set<SourceFile>();
  for (const pattern of [HEADER_MIDDLEWARE_PATTERN, MANUAL_HEADER_PATTERN]) {
    for (const source of projectSourcesMatching(program, pattern)) {
      if (isTestSource(source.fileName)) continue;
      if (packageRootOf(program, source.fileName) === serverPackage) return true;
      shared.add(source);
    }
  }
  return shared.size > 0 && registeredHeaderMiddleware(call, context, shared);
}

function checkCall(call: CallExpression, context: SecurityRuleContext) {
  const framework = startedServerFramework(call, context.checker);
  if (!framework) return;
  const file = call.getSourceFile().fileName;
  if (context.fileContext.isTestSource) return;
  if (registeredTestSource.test(normalizeSlashes(workspaceScopedPath(file, testRelativePath)))) return;
  if (packageHandlesSecurityHeaders(call, context)) return;
  context.report(call, RULE_ID, MESSAGES[framework], CONTEXTUAL_REASON);
}

export { checkCall };
