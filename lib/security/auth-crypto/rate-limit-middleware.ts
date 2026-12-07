// Rate limits applied in framework middleware: Next `middleware.ts`/`proxy.ts`, SvelteKit
// `hooks.server.ts`, Nuxt `server/middleware/**` and `nuxt-security`, Adonis `start/kernel.ts`. Such a
// limit cannot be tied to one route, so it covers every file-routed or Adonis route of the project.
import { ts } from '../../performance/engine/compiler.js';
import { isProjectSource } from '../taint/summaries.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import type { Node, SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../shared/types.js';

const middlewareFile =
  /(?:^|\/)(?:middleware|proxy|hooks\.server(?:\/index)?|server\/middleware\/.+|start\/kernel)\.[cm]?[jt]sx?$/;
const nuxtConfigFile = /(?:^|\/)nuxt\.config\.[cm]?[jt]s$/;
// nuxt-security enables its `rateLimiter` unless the config turns it off.
const nuxtSecurityModule = /['"]nuxt-security['"]/;
const nuxtRateLimiterOff = /rateLimiter\s*:\s*false/;
// Names and package specifiers of limiters: `@upstash/ratelimit`, `sveltekit-rate-limiter`,
// `limiter.consume(...)`, `checkRateLimit(...)`, `throttle`.
const limiterWord = /rate-?limit|limiter|slow-?down|throttl/i;

const limitedPrograms = new WeakMap<ProgramAdapter, boolean>();

// Identifiers and string literals only, so a comment such as "TODO: add rate limiting" does not count.
function mentionsLimiter(source: SourceFile) {
  if (!limiterWord.test(source.text)) return false;
  let found = false;
  (function visit(node: Node): void {
    if (found) return;
    if ((ts.isIdentifier(node) || ts.isStringLiteralLike(node)) && limiterWord.test(node.text)) found = true;
    else ts.forEachChild(node, visit);
  })(source);
  return found;
}

function appliesFrameworkLimit(source: SourceFile) {
  const fileName = normalizeSlashes(source.fileName);
  if (nuxtConfigFile.test(fileName))
    return nuxtSecurityModule.test(source.text) && !nuxtRateLimiterOff.test(source.text);
  return middlewareFile.test(fileName) && mentionsLimiter(source);
}

// Cached per program: some framework middleware file of the project applies a rate limit.
function frameworkMiddlewareLimited(program: ProgramAdapter) {
  const cached = limitedPrograms.get(program);
  if (cached !== undefined) return cached;
  const sources = (program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? []).filter(isProjectSource);
  const limited = sources.some(appliesFrameworkLimit);
  limitedPrograms.set(program, limited);
  return limited;
}

export { frameworkMiddlewareLimited };
