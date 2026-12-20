import { test } from 'node:test';
import assert from 'node:assert/strict';
import { withProgram } from '../performance/helpers.js';
import { analyzeFile } from '../../lib/security/analyze.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'auth-route-without-rate-limit';

// Findings of the rule in `file`, one of `files`, as [line, contextual] pairs.
function findingsIn(file: string, files: Record<string, string>) {
  return withProgram('export {};', files, (program) => {
    const source = program
      .getSourceFiles?.()
      .find((candidate) => candidate.fileName.replaceAll('\\', '/').endsWith(`/${file}`));
    assert.ok(source, file);
    return analyzeFile(program, source)
      .filter((finding: LocatedFinding) => finding.ruleId === ruleId)
      .map((finding: LocatedFinding) => [finding.line, Boolean(finding.contextualReason)]);
  });
}

function assertReported(file: string, files: Record<string, string>, line: number) {
  assert.deepEqual(findingsIn(file, files), [[line, false]]);
}

function assertQuiet(file: string, files: Record<string, string>) {
  assert.deepEqual(findingsIn(file, files), []);
}

const nextLogin = 'app/api/auth/login/route.ts';
const plainPost = `export async function GET() {
  return new Response('form');
}
export async function POST(request: Request) {
  return Response.json(await request.json());
}`;
const upstashPost = `import { Ratelimit } from '@upstash/ratelimit';
declare const redis: unknown;
const ratelimit = new Ratelimit({ redis, limiter: Ratelimit.slidingWindow(5, '1 m') });
export async function POST(request: Request) {
  const { success } = await ratelimit.limit(request.headers.get('x-forwarded-for') ?? 'anonymous');
  if (!success) return new Response('Too many attempts', { status: 429 });
  return Response.json(await request.json());
}`;

test('a Next login route handler is reported, and not with @upstash/ratelimit in the handler', () => {
  assertReported(nextLogin, { [nextLogin]: plainPost }, 4);
  assertQuiet(nextLogin, { [nextLogin]: upstashPost });
});

test('Next routes off credential paths, catch-all auth routes and auth-library routes are quiet', () => {
  assertQuiet('app/api/orders/route.ts', { 'app/api/orders/route.ts': plainPost });
  assertQuiet('app/api/csrf-token/route.ts', { 'app/api/csrf-token/route.ts': plainPost });
  assertQuiet('app/api/auth/[...nextauth]/route.ts', { 'app/api/auth/[...nextauth]/route.ts': plainPost });
  const nextAuth = `import NextAuth from 'next-auth';\nvoid NextAuth;\n${plainPost}`;
  assertQuiet(nextLogin, { [nextLogin]: nextAuth });
});

test('a limiter in Next middleware covers the route, and a comment about one does not', () => {
  const middleware = `import { Ratelimit } from '@upstash/ratelimit';
declare const redis: unknown;
const ratelimit = new Ratelimit({ redis, limiter: Ratelimit.slidingWindow(5, '1 m') });
export async function middleware(request: Request) {
  await ratelimit.limit(request.url);
}`;
  assertQuiet(nextLogin, { [nextLogin]: plainPost, 'middleware.ts': middleware });
  const comment = '// TODO: add a rate limit here\nexport function middleware() {}';
  assertReported(nextLogin, { [nextLogin]: plainPost, 'src/middleware.ts': comment }, 4);
});

test('a Next middleware that only imports a limiter, or sits below the app directory, does not cover the route', () => {
  const unused = `import { Ratelimit } from '@upstash/ratelimit';
export function middleware() {}`;
  assertReported(nextLogin, { [nextLogin]: plainPost, 'middleware.ts': unused }, 4);
  const nested = `declare function checkRateLimit(): void;
export function middleware() {
  checkRateLimit();
}`;
  assertReported(nextLogin, { [nextLogin]: plainPost, 'app/admin/middleware.ts': nested }, 4);
});

test('a limited handler exported by name is accepted, and a bare new limiter is not', () => {
  const byName = `declare function checkRateLimit(request: Request): Promise<void>;
async function handler(request: Request) {
  await checkRateLimit(request);
  return Response.json(await request.json());
}
export const POST = handler;`;
  assertQuiet(nextLogin, { [nextLogin]: byName });
  const constructed = `declare class RetryAfterRateLimiter { constructor(options: unknown) }
export async function POST(request: Request) {
  new RetryAfterRateLimiter({ IP: [10, 'h'] });
  return Response.json(await request.json());
}`;
  assertReported(nextLogin, { [nextLogin]: constructed }, 2);
});

test('a Next pages API login is reported, and not when wrapped in a limiter', () => {
  const file = 'pages/api/auth/signup.ts';
  const handler = 'export default async function handler(request: unknown, response: unknown) {}';
  assertReported(file, { [file]: handler }, 1);
  const wrapped = `declare function withRateLimit<T>(handler: T): T;
export default withRateLimit(async function handler(request: unknown, response: unknown) {});`;
  assertQuiet(file, { [file]: wrapped });
});

test('a credential server action is reported, and not other actions or auth-library ones', () => {
  const file = 'app/actions.ts';
  const actions = `'use server';
export async function signIn(formData: FormData) {
  return formData.get('email');
}
export async function createPost(formData: FormData) {
  return formData.get('title');
}`;
  assertReported(file, { [file]: actions }, 2);
  const nextAuth = `'use server';
import { signIn as authSignIn } from 'next-auth/react';
export async function signIn(formData: FormData) {
  return authSignIn('credentials', formData);
}`;
  assertQuiet(file, { [file]: nextAuth });
});

test('a Remix login action is reported, and not with a limiter or on other routes', () => {
  const file = 'app/routes/_auth.login.tsx';
  const action = `export async function action({ request }: { request: Request }) {
  return request.formData();
}`;
  assertReported(file, { [file]: action }, 1);
  assertQuiet('app/routes/posts.new.tsx', { 'app/routes/posts.new.tsx': action });
  const limited = `declare const rateLimiter: { consume(key: string): Promise<void> };
export async function action({ request }: { request: Request }) {
  await rateLimiter.consume(request.url);
  return request.formData();
}`;
  assertQuiet(file, { [file]: limited });
});

test('SvelteKit login actions are reported, and not with sveltekit-rate-limiter', () => {
  const file = 'src/routes/login/+page.server.ts';
  const actions = `export const actions = {
  default: async ({ request }: { request: Request }) => request.formData(),
};`;
  assertReported(file, { [file]: actions }, 2);
  const limited = `import { RetryAfterRateLimiter } from 'sveltekit-rate-limiter/server';
const limiter = new RetryAfterRateLimiter({ IP: [10, 'h'] });
export const actions = {
  default: async (event: { request: Request }) => {
    if (await limiter.isLimited(event)) return { status: 429 };
    return event.request.formData();
  },
};`;
  assertQuiet(file, { [file]: limited });
});

test('a SvelteKit signup endpoint is reported, and not with a limiter in hooks.server.ts', () => {
  const file = 'src/routes/api/signup/+server.ts';
  const endpoint = 'export async function POST({ request }: { request: Request }) {\n  return request.json();\n}';
  assertReported(file, { [file]: endpoint }, 1);
  const constructed = `import { RetryAfterRateLimiter } from 'sveltekit-rate-limiter/server';
export const limiter = new RetryAfterRateLimiter({ IP: [10, 'h'] });`;
  assertReported(file, { [file]: endpoint, 'src/hooks.server.ts': constructed }, 1);
  const hooks = `${constructed}
export async function handle({ event, resolve }: { event: unknown; resolve(event: unknown): unknown }) {
  if (await limiter.isLimited(event)) return new Response('Too many requests', { status: 429 });
  return resolve(event);
}`;
  assertQuiet(file, { [file]: endpoint, 'src/hooks.server.ts': hooks });
});

test('a Nuxt login route is reported, and not GET routes or with nuxt-security', () => {
  const file = 'server/api/auth/login.post.ts';
  const handler =
    'declare function defineEventHandler(handler: unknown): unknown;\nexport default defineEventHandler(async () => ({}));';
  assertReported(file, { [file]: handler }, 2);
  assertQuiet('server/api/auth/login.get.ts', { 'server/api/auth/login.get.ts': handler });
  const config = (security: string) => `export default { modules: ['nuxt-security'], security: { ${security} } };`;
  assertQuiet(file, { [file]: handler, 'nuxt.config.ts': config('') });
  assertReported(file, { [file]: handler, 'nuxt.config.ts': config('rateLimiter: false') }, 2);
  const commented = `// modules: ['nuxt-security'],
export default { modules: [] };`;
  assertReported(file, { [file]: handler, 'nuxt.config.ts': commented }, 2);
  const middleware = `declare const rateLimiter: { consume(key: string): Promise<void> };
export default defineEventHandler(async () => {
  await rateLimiter.consume('client');
});
declare function defineEventHandler(handler: unknown): unknown;`;
  assertQuiet(file, { [file]: handler, 'server/middleware/limits.ts': middleware });
});

const adonisRoutes = (suffix: string) => `import router from '@adonisjs/core/services/router';
import { throttle } from './limiter.js';
const SessionController = () => import('./session_controller.js');
void throttle;
router.post('/login', [SessionController, 'store'])${suffix};`;
const plainController = `export default class SessionController {
  async store() {}
}`;
const adonisLimiter = 'export declare const throttle: unknown;';

test('an Adonis login route is reported, and not with a chained or group throttle', () => {
  const files = (routes: string, controller = plainController) => ({
    'start/routes.ts': routes,
    'start/session_controller.ts': controller,
    'start/limiter.ts': adonisLimiter,
  });
  assertReported('start/routes.ts', files(adonisRoutes('')), 5);
  assertQuiet('start/routes.ts', files(adonisRoutes(".as('login').use(throttle)")));
  const group = `import router from '@adonisjs/core/services/router';
import { throttle } from './limiter.js';
const SessionController = () => import('./session_controller.js');
router
  .group(() => {
    router.post('/login', [SessionController, 'store']);
  })
  .prefix('/auth')
  .use(throttle);`;
  assertQuiet('start/routes.ts', files(group));
  const penalized = `import limiter from '@adonisjs/limiter/services/main';
export default class SessionController {
  async store() {
    await limiter.use({ requests: 5, duration: '1 min' }).penalize('key', async () => undefined);
  }
}`;
  assertQuiet('start/routes.ts', files(adonisRoutes(''), penalized));
});

test('an Adonis route with an inline handler is covered by a limiter in start/kernel.ts', () => {
  const routes = `import router from '@adonisjs/core/services/router';
router.post('/login', async () => {});`;
  assertReported('start/routes.ts', { 'start/routes.ts': routes }, 2);
  const kernel = `declare const router: { use(middleware: unknown[]): void };
declare function throttleRequests(): unknown;
router.use([throttleRequests()]);`;
  assertQuiet('start/routes.ts', { 'start/routes.ts': routes, 'start/kernel.ts': kernel });
});

test('a token only in a dynamic segment and two-factor management routes are contextual, a login is not', () => {
  for (const file of [
    'app/api/uploads/[token]/route.ts',
    'app/api/2fa/setup/cancel/route.ts',
    'app/api/teams/[teamId]/2fa/route.ts',
    // A token exchange takes a credential the application issued.
    'app/api/auth/token/route.ts',
  ])
    assert.deepEqual(findingsIn(file, { [file]: plainPost }), [[4, true]], file);
  assertReported('app/api/2fa/verify/route.ts', { 'app/api/2fa/verify/route.ts': plainPost }, 4);
  assertReported(nextLogin, { [nextLogin]: plainPost }, 4);
});
