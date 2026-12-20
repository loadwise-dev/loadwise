import { test } from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { packagePath } from '../../lib/shared/package-root.js';
import { withProgram } from '../performance/helpers.js';
import { analyzeFile } from '../../lib/security/analyze.js';
import { findingsOf } from './exposure-helpers.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'auth-route-without-rate-limit';
const express = "import express from 'express';\nconst app = express();\ndeclare const loginHandler: any;\n";

function reported(source: string, files: Record<string, string> = {}) {
  const findings = findingsOf(ruleId, source, files);
  return { defaults: findings.filter((finding: LocatedFinding) => !finding.contextualReason), all: findings };
}

test('a login route with no limiter anywhere is reported', () => {
  const source = `${express}app.post('/login', loginHandler);`;
  const { defaults } = reported(source);
  assert.equal(defaults.length, 1);
  const outside = path.join(path.parse(process.cwd()).root, 'loadwise-unanchored-test-fixture', '__tests__/server.ts');
  const virtualPath = path.relative(packagePath('test/performance/virtual-project'), outside).replaceAll('\\', '/');
  const filenames = [
    'src/specs/server.ts',
    'src/stories/server.ts',
    'src/integration-tests/server.ts',
    'src/__tests__/server.ts',
    virtualPath,
  ];
  withProgram('export {};', Object.fromEntries(filenames.map((file) => [file, source])), (program) => {
    for (const [index, file] of filenames.entries()) {
      const sourceFile = program
        .getSourceFiles?.()
        .find((candidate) =>
          file === virtualPath
            ? path.normalize(candidate.fileName) === outside
            : candidate.fileName.replaceAll('\\', '/').endsWith(file),
        );
      assert.ok(sourceFile);
      const flags = analyzeFile(program, sourceFile)
        .filter((finding) => finding.ruleId === ruleId)
        .map(({ contextualReason }) => Boolean(contextualReason));
      assert.deepEqual(flags, [[false], [true], [true], [], []][index], file);
    }
  });
});

test('other credential paths and methods are reported', () => {
  const source = `${express}
app.post('/api/auth/forgot-password', loginHandler);
app.put('/signup', (req: any, res: any) => res.send('ok'));
app.all('/verify-otp', loginHandler);
router.route('/register').post(loginHandler);
declare const router: any;`;
  assert.equal(reported(source).defaults.length, 4);
});

test('Nest login decorators are reported', () => {
  const source = `import { Controller, Post } from '@nestjs/common';
@Controller('auth')
export class AuthController {
  @Post('login')
  login() {}
}`;
  assert.equal(reported(source).defaults.length, 1);
});

test('a public setup decorator alone does not establish a one-time registration guard', () => {
  const source = [
    "import { Controller, Post } from '@nestjs/common';",
    "import { Authenticated } from './auth';",
    "@Controller('accounts') class Accounts {",
    "  @Post('sign-up') @Authenticated({ public: true, setup: true }) initial() {}",
    "  @Post('register') @Authenticated({ public: true, setup: false }) regular() {}",
    "  @Post('login') @Authenticated({ public: true, setup: true }) login() {}",
    "  @Post('sign-up') @Authenticated({ public: true, setup: true, ...options }) uncertain() {}",
    '}',
  ].join('\n');
  const { defaults, all } = reported(source);
  assert.deepEqual(
    defaults.map(({ line }) => line),
    [5, 6, 7],
  );
  assert.equal(all.length, 4);
  assert.match(all[0].message, /setup/i);
  assert.match(all[0].contextualReason ?? '', /setup registration/);
});

test('Nest compound token routes are reported only when the handler takes input', () => {
  const controller = (route: string, parameters: string) => `import { Controller, Post, Body } from '@nestjs/common';
@Controller('queue')
export class QueueController {
  @Post('${route}')
  issue(${parameters}) {}
}`;
  assert.equal(reported(controller('queue-token', '')).all.length, 0);
  assert.equal(reported(controller('csrf-token', '')).all.length, 0);
  // A token endpoint exchanges a credential the application issued, unless the handler reads a password.
  const compound = reported(controller('queue-token', '@Body() body: unknown'));
  assert.equal(compound.defaults.length, 0);
  assert.deepEqual([compound.all[0].line, compound.all[0].column], [4, 4]);
  const standalone = reported(controller('token', ''));
  assert.equal(standalone.defaults.length, 0);
  assert.deepEqual([standalone.all[0].line, standalone.all[0].column], [4, 4]);
  assert.match(standalone.all[0].contextualReason ?? '', /single-use or high-entropy/);
  const oauth = (body: string) => `import { Controller, Post, Body } from '@nestjs/common';
@Controller('oauth')
export class OAuthController {
  @Post('token')
  exchange(${body}) {}
}`;
  assert.equal(reported(oauth('')).defaults.length, 0);
  assert.equal(reported(oauth('')).all.length, 1);
  const passwordGrant = reported(oauth('@Body() body: { username: string; password: string }')).defaults;
  assert.equal(passwordGrant.length, 1);
  assert.deepEqual([passwordGrant[0].line, passwordGrant[0].column], [4, 4]);
});

test('a limiter in the same registration is accepted', () => {
  const source = `${express}import rateLimit from 'express-rate-limit';
const loginLimiter = rateLimit({ windowMs: 60000, max: 5 });
app.post('/login', loginLimiter, loginHandler);
app.post('/signup', rateLimit({ max: 3 }), loginHandler);`;
  assert.equal(reported(source).all.length, 0);
});

test('Fastify route options with a rate limit are accepted', () => {
  const source = `import Fastify from 'fastify';
const fastify = Fastify();
declare const handler: any;
fastify.post('/login', { config: { rateLimit: { max: 5, timeWindow: '1 minute' } } }, handler);`;
  assert.equal(reported(source).all.length, 0);
});

test('a global app.use limiter is accepted', () => {
  const source = `${express}import rateLimit from 'express-rate-limit';
app.use(rateLimit({ max: 100 }));
app.post('/login', loginHandler);`;
  assert.equal(reported(source).all.length, 0);
});

test('a limiter on a separate path does not protect login', () => {
  const source = `${express}import rateLimit from 'express-rate-limit';
app.use('/health', rateLimit({ max: 100 }));
app.post('/login', loginHandler);`;
  assert.equal(reported(source).all.length, 1);
});

test('a global limiter in another file is accepted', () => {
  const files = {
    'limits.ts':
      "import rateLimit from 'express-rate-limit';\nexport const app: any = {};\napp.use(rateLimit({ max: 5 }));",
  };
  assert.equal(reported(`${express}app.post('/login', loginHandler);`, files).all.length, 0);
});

test('Nest throttler decorators and guards are accepted', () => {
  const source = `import { Controller, Post, UseGuards } from '@nestjs/common';
import { Throttle, ThrottlerGuard } from '@nestjs/throttler';
@Controller('auth')
export class AuthController {
  @Throttle({ default: { limit: 5, ttl: 60000 } })
  @Post('login')
  login() {}
}
@UseGuards(ThrottlerGuard)
@Controller('users')
export class UsersController {
  @Post('register')
  register() {}
}`;
  assert.equal(reported(source).all.length, 0);
});

const nestLoginController = `import { Controller, Post } from '@nestjs/common';
@Controller('auth')
export class LoginController {
  @Post('login')
  login() {}
}`;

// The finding sits on the `@Post('login')` decorator, line 4 of `nestLoginController`.
function assertNestLoginReported(files: Record<string, string>) {
  const { defaults } = reported(nestLoginController, files);
  assert.equal(defaults.length, 1);
  assert.deepEqual([defaults[0].line, defaults[0].column], [4, 4]);
}

test('a project-local limiter applied to the Nest application in a bootstrap is accepted', () => {
  const files = {
    'app-bootstrap.ts': `export function configureApplication(app: INestApplication, env: unknown) {
  app.use(createAuthRateLimitMiddlewareFromEnv(env));
}
declare function createAuthRateLimitMiddlewareFromEnv(env: unknown): any;
interface INestApplication { use(handler: unknown): void }`,
  };
  assert.equal(reported(nestLoginController, files).all.length, 0);
});

test('a project-local limiter applied to a different app still leaves the Nest login reported', () => {
  const files = {
    'other.ts': `import express from 'express';
const other = express();
declare function createRateLimitMiddleware(): any;
other.use(createRateLimitMiddleware());`,
  };
  assertNestLoginReported(files);
});

const pathScopedBootstrap = `import { NestFactory } from '@nestjs/core';
declare const AppModule: unknown;
declare function createRateLimitMiddleware(): any;
export async function main() {
  const app = await NestFactory.create(AppModule);
  app.use('/health', createRateLimitMiddleware());
}`;

test('a limiter mounted on a path of the Nest application does not cover the login', () => {
  assertNestLoginReported({ 'a.ts': pathScopedBootstrap });
});

const nestBootstrap = (name: string, limited: boolean) => `import { NestFactory } from '@nestjs/core';
declare const AppModule: unknown;
declare function createRateLimitMiddleware(): any;
export async function ${name}() {
  const app = await NestFactory.create(AppModule);
  ${limited ? 'app.use(createRateLimitMiddleware());' : ''}
}`;

test('a limiter on one of two Nest applications still leaves the Nest login reported', () => {
  const files = { 'a.ts': nestBootstrap('limitedMain', true), 'b.ts': nestBootstrap('plainMain', false) };
  assertNestLoginReported(files);
});

test('a limiter on the only NestFactory application is accepted, and when every application is limited', () => {
  assert.equal(reported(nestLoginController, { 'a.ts': nestBootstrap('main', true) }).all.length, 0);
  const both = { 'a.ts': nestBootstrap('first', true), 'b.ts': nestBootstrap('second', true) };
  assert.equal(reported(nestLoginController, both).all.length, 0);
});

test('an initializer that only mentions NestFactory is not a Nest application', () => {
  const files = {
    'other.ts': `declare function createOtherApplication(name: string): any;
declare function createRateLimitMiddleware(): any;
const other = createOtherApplication('NestFactory');
other.use(createRateLimitMiddleware());`,
  };
  assertNestLoginReported(files);
});

const limiterImportLine = "import rateLimit from 'express-rate-limit';\n";
const loginRoute = `${express}app.post('/login', loginHandler);`;

test('a limiter in a module unrelated to the route is still reported by default', () => {
  const files = { 'unused.ts': `${limiterImportLine}export const unused = rateLimit({ max: 1 });` };
  const { defaults, all } = reported(loginRoute, files);
  assert.equal(defaults.length, 1);
  assert.equal(all.length, 1);
});

test('a limiter imported in the route file itself is contextual', () => {
  const { defaults, all } = reported(`${limiterImportLine}const unused = rateLimit({ max: 1 });
${loginRoute}`);
  assert.equal(defaults.length, 0);
  assert.equal(all.length, 1);
});

test('a limiter in a module the route file imports is contextual', () => {
  const files = { 'limits.ts': `${limiterImportLine}export const unused = rateLimit({ max: 1 });` };
  const { defaults, all } = reported(
    `import { unused } from './limits';
void unused;
${loginRoute}`,
    files,
  );
  assert.equal(defaults.length, 0);
  assert.equal(all.length, 1);
});

test('a limiter in app setup that imports the route file is contextual', () => {
  const files = {
    'app.ts': `${limiterImportLine}import './main';
export const unused = rateLimit({ max: 1 });`,
  };
  const { defaults, all } = reported(loginRoute, files);
  assert.equal(defaults.length, 0);
  assert.equal(all.length, 1);
});

test('non-credential routes, GET routes and HTTP clients are not reported', () => {
  const source = `${express}import axios from 'axios';
declare const credentials: any;
app.post('/orders', loginHandler);
app.get('/login', loginHandler);
app.post('/tokens/list', loginHandler);
app.post('/footprint', loginHandler);
axios.post('/login', credentials);`;
  assert.equal(reported(source).all.length, 0);
});

test('a limiter from another module applied to the route app is accepted', () => {
  const files = { 'limits.ts': `${limiterImportLine}export const loginLimiter = rateLimit({ max: 5 });` };
  const source = `${express}import { loginLimiter } from './limits';
app.use(loginLimiter);
app.post('/login', loginHandler);`;
  assert.equal(reported(source, files).all.length, 0);
});

test('a router mounted on an app that applies a limiter is accepted', () => {
  const source = `${express}${limiterImportLine}const authRouter = express.Router();
app.use(rateLimit({ max: 100 }));
app.use('/auth', authRouter);
authRouter.post('/login', loginHandler);`;
  assert.equal(reported(source).all.length, 0);
});

test('a limiter applied only to another router in the route file is contextual', () => {
  const source = `${express}${limiterImportLine}const adminRouter = express.Router();
adminRouter.use(rateLimit({ max: 100 }));
app.use('/admin', adminRouter);
app.post('/login', loginHandler);`;
  const { defaults, all } = reported(source);
  assert.equal(defaults.length, 0);
  assert.equal(all.length, 1);
  assert.match(all[0].contextualReason ?? '', /another app or router/);
});

// Review fix: these cases used to credit a conditional limiter, a limiter registered after the mount and one
// protected mount of a router mounted twice. Express runs middleware in registration order, a conditional
// install may not run, and every mount a route is reachable through needs a limiter.
test('a limiter on a path prefix covers routers mounted at or below it', () => {
  const routes = `import express from 'express';
declare const loginHandler: any;
export const authRouter = express.Router();
authRouter.post('/login', loginHandler);
export const passwordRouter = express.Router();
passwordRouter.post('/forgot-password', loginHandler);`;
  const app = `import express from 'express';
${limiterImportLine}import { authRouter, passwordRouter } from './routes';
const app = express();
const authLimiter = rateLimit({ max: 5 });
app.use('/api/v1/auth', authLimiter);
app.use('/api/v1/auth', authRouter);
app.use('/api/v1', passwordRouter);
app.post('/api/v1/auth/token', (req: any, res: any) => res.send('ok'));
app.post('/api/v1/authors/login', (req: any, res: any) => res.send('ok'));`;
  const { all } = reported(app, { 'routes.ts': routes });
  assert.deepEqual(
    all.map((finding: LocatedFinding) => finding.line),
    [10],
  );
  const routeFindings = findingsOf(ruleId, routes, { 'app.ts': app.replace("'./routes'", "'./main'") });
  assert.deepEqual(
    routeFindings.map((finding: LocatedFinding) => finding.line),
    [6],
  );
});

test('a conditionally installed limiter leaves the route contextual', () => {
  const source = `${express}${limiterImportLine}const limiter = rateLimit({ max: 5 });
const authRouter = express.Router();
declare const production: boolean;
if (production) app.use('/auth', limiter);
app.use('/auth', authRouter);
authRouter.post('/login', loginHandler);
production && app.use(limiter);
app.post('/token', loginHandler);`;
  const { defaults, all } = reported(source);
  assert.equal(defaults.length, 0);
  assert.equal(all.length, 2);
  for (const finding of all) assert.match(finding.contextualReason ?? '', /only when a condition holds/);
});

test('a limiter registered after the route or the router mount does not cover it', () => {
  const direct = `${express}${limiterImportLine}const limiter = rateLimit({ max: 5 });
app.post('/auth/login', loginHandler);
app.use('/auth', limiter);`;
  assert.equal(reported(direct).all.length, 1);
  const mounted = `${express}${limiterImportLine}const limiter = rateLimit({ max: 5 });
const authRouter = express.Router();
authRouter.post('/login', loginHandler);
app.use('/auth', authRouter);
app.use(limiter);`;
  assert.equal(reported(mounted).all.length, 1);
});

const routerApp = (mounts: string) => `import express from 'express';
${limiterImportLine}declare const loginHandler: any;
const limiter = rateLimit({ max: 5 });
const app = express();
const authRouter = express.Router();
authRouter.post('/login', loginHandler);
${mounts}`;

test('a router reached through two parents needs a limiter at the path each one mounts it at', () => {
  const mounts = (limitedPrefix: string) => `const v1 = express.Router();
const v2 = express.Router();
v1.use('/v1', authRouter);
v2.use('/v2', authRouter);
app.use('${limitedPrefix}', limiter);
app.use('/api', v1);
app.use('/api', v2);`;
  assert.equal(reported(routerApp(mounts('/api'))).all.length, 0);
  assert.equal(reported(routerApp(mounts('/api/v2'))).all.length, 1);
  assert.equal(reported(routerApp(mounts('/api/v3'))).all.length, 1);
  const legacy = `app.use('/auth', limiter);
app.use('/auth', authRouter);
app.use('/legacy', authRouter);`;
  assert.equal(reported(routerApp(legacy)).all.length, 1);
});

test('a path-scoped limiter does not cover a router mounted at a run-time prefix', () => {
  const dynamic = `declare const prefix: string;
app.use('/login', limiter);
app.use(prefix, authRouter);`;
  assert.equal(reported(routerApp(dynamic)).all.length, 1);
  const constant = `const prefix = '/api';
app.use('/api/login', limiter);
app.use(prefix, authRouter);`;
  assert.equal(reported(routerApp(constant)).all.length, 0);
  const global = `declare const prefix: string;
app.use(limiter);
app.use(prefix, authRouter);`;
  assert.equal(reported(routerApp(global)).all.length, 0);
});

// Review fix: a limiter applied to the mounting app after the mount in another file used to be credited by the
// order-blind check for a global limiter anywhere in the project.
test('a limiter applied after mounting a router from another file does not cover its routes', () => {
  const routes = `import express from 'express';
declare const loginHandler: any;
export const router = express.Router();
router.post('/login', loginHandler);`;
  const app = (uses: string) => `import express from 'express';
${limiterImportLine}import { router } from './main';
const app = express();
const limiter = rateLimit({ max: 5 });
${uses}`;
  const late = findingsOf(ruleId, routes, { 'app.ts': app("app.use('/auth', router);\napp.use(limiter);") });
  assert.equal(late.length, 1);
  assert.match(late[0].contextualReason ?? '', /after the route or its router is registered/);
  const early = findingsOf(ruleId, routes, { 'app.ts': app("app.use(limiter);\napp.use('/auth', router);") });
  assert.equal(early.length, 0);
});
