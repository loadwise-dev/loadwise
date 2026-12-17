// Rate limits applied in framework middleware: Next `middleware.ts`/`proxy.ts`, SvelteKit
// `hooks.server.ts`, Nuxt `server/middleware/**` and `nuxt-security`, Adonis `start/kernel.ts`. Such a
// limit cannot be tied to one route, so it covers every file-routed or Adonis route of the project.
import { ts } from '../../shared/analysis/compiler.js';
import { isProjectSource } from '../taint/summaries.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import type { Node, SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../shared/types.js';

// Next runs `middleware.ts`/`proxy.ts` only beside its `app` or `pages` directory, and SvelteKit runs
// `hooks.server.ts` only beside its `routes` directory.
const nextMiddleware = /^(.*\/)(?:middleware|proxy)\.[cm]?[jt]sx?$/;
const svelteKitHooks = /^(.*\/)hooks\.server(?:\/index)?\.[cm]?[jt]s$/;
const anywhereMiddleware = /(?:^|\/)(?:server\/middleware\/.+|start\/kernel)\.[cm]?[jt]s$/;
const nuxtConfigFile = /(?:^|\/)nuxt\.config\.[cm]?[jt]s$/;
// Names of limiters and the calls that enforce them: `ratelimit.limit(...)`, `limiter.consume(...)`,
// `checkRateLimit(...)`, `throttle(...)`.
const limiterWord = /rate-?limit|limiter|slow-?down|throttl/i;

const limitedPrograms = new WeakMap<ProgramAdapter, boolean>();

// A call whose callee names a limiter, so an unused import, a bare `new` or a comment does not count.
function callsLimiter(source: SourceFile) {
  if (!limiterWord.test(source.text)) return false;
  let found = false;
  (function visit(node: Node): void {
    if (found) return;
    if (ts.isCallExpression(node) && limiterWord.test(node.expression.getText(source))) found = true;
    else ts.forEachChild(node, visit);
  })(source);
  return found;
}

function propertyName(node: Node | undefined) {
  return node && ts.isPropertyAssignment(node) && ts.isIdentifier(node.name) ? node.name.text : undefined;
}

// nuxt-security in the `modules` list turns its `rateLimiter` on unless `security.rateLimiter` is
// `false`.
function nuxtSecurityLimits(source: SourceFile) {
  let enabled = false;
  let turnedOff = false;
  (function visit(node: Node): void {
    if (ts.isStringLiteral(node) && node.text === 'nuxt-security' && ts.isArrayLiteralExpression(node.parent))
      enabled ||= propertyName(node.parent.parent) === 'modules';
    if (
      propertyName(node) === 'rateLimiter' &&
      ts.isPropertyAssignment(node) &&
      node.initializer.kind === ts.SyntaxKind.FalseKeyword
    )
      turnedOff ||= propertyName(node.parent.parent) === 'security';
    ts.forEachChild(node, visit);
  })(source);
  return enabled && !turnedOff;
}

// `<directory>/middleware.ts` counts when the project has `<directory>/app/` or `<directory>/pages/`.
function isFrameworkMiddleware(fileName: string, projectFiles: readonly string[]) {
  if (anywhereMiddleware.test(fileName)) return true;
  const next = nextMiddleware.exec(fileName)?.[1];
  if (next && projectFiles.some((file) => file.startsWith(`${next}app/`) || file.startsWith(`${next}pages/`)))
    return true;
  const hooks = svelteKitHooks.exec(fileName)?.[1];
  return Boolean(hooks && projectFiles.some((file) => file.startsWith(`${hooks}routes/`)));
}

function appliesFrameworkLimit(source: SourceFile, projectFiles: readonly string[]) {
  const fileName = normalizeSlashes(source.fileName);
  if (nuxtConfigFile.test(fileName)) return nuxtSecurityLimits(source);
  return isFrameworkMiddleware(fileName, projectFiles) && callsLimiter(source);
}

function projectSources(program: ProgramAdapter) {
  return (program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? []).filter(isProjectSource);
}

// Cached per program: some framework middleware file of the project applies a rate limit.
function frameworkMiddlewareLimited(program: ProgramAdapter) {
  const cached = limitedPrograms.get(program);
  if (cached !== undefined) return cached;
  const sources = projectSources(program);
  const projectFiles = sources.map((source) => normalizeSlashes(source.fileName));
  const limited = sources.some((source) => appliesFrameworkLimit(source, projectFiles));
  limitedPrograms.set(program, limited);
  return limited;
}

// The project's framework middleware files, for a protection that is recognised by declaration
// rather than by a limiter's name.
function frameworkMiddlewareFiles(program: ProgramAdapter): SourceFile[] {
  const sources = projectSources(program);
  const projectFiles = sources.map((source) => normalizeSlashes(source.fileName));
  return sources.filter((source) => isFrameworkMiddleware(normalizeSlashes(source.fileName), projectFiles));
}

export { frameworkMiddlewareFiles, frameworkMiddlewareLimited };
