// express-missing-helmet: Express, NestJS, Fastify, Koa or Hono (on Node) server app without security
// header middleware. A hardcoded JWT fallback secret (`process.env.X || 'literal'`) is covered by
// hardcoded-secret in auth-crypto/secrets.cjs.
import { workspaceScopedPath } from '../../shared/analysis/execution-context.js';
import { testRelativePath } from '../../performance/request/node-fs-context.js';
import { startedServerFramework } from '../../performance/request/server-app-start.js';
import type { ServerFramework } from '../../performance/request/server-app-start.js';
import type { CallExpression, SourceFile } from 'typescript';
import type { ProgramAdapter, SecurityRuleContext } from '../../shared/types.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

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

const headerHandlingByProgram = new WeakMap<ProgramAdapter, boolean>();

function isProjectSource(file: SourceFile) {
  return !file.isDeclarationFile && !/[\\/]node_modules[\\/]/.test(file.fileName);
}

function programHandlesSecurityHeaders(program: ProgramAdapter) {
  const listSources = program?.getToolingSourceFiles ?? program?.getSourceFiles;
  if (!listSources) return false;
  if (!headerHandlingByProgram.has(program)) {
    const handled = listSources
      .call(program)
      .some(
        (file) =>
          isProjectSource(file) && (HEADER_MIDDLEWARE_PATTERN.test(file.text) || MANUAL_HEADER_PATTERN.test(file.text)),
      );
    headerHandlingByProgram.set(program, handled);
  }
  return headerHandlingByProgram.get(program);
}

function checkCall(call: CallExpression, context: SecurityRuleContext) {
  const framework = startedServerFramework(call, context.checker);
  if (!framework) return;
  const file = call.getSourceFile().fileName;
  if (context.fileContext.isTestSource) return;
  if (registeredTestSource.test(normalizeSlashes(workspaceScopedPath(file, testRelativePath)))) return;
  if (programHandlesSecurityHeaders(context.program)) return;
  context.report(call, RULE_ID, MESSAGES[framework], CONTEXTUAL_REASON);
}

export { checkCall };
