import assert from 'node:assert/strict';
import { test } from 'node:test';
import { withProgram } from '../helpers.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import type { ProgramAdapter } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';
import { sourceFileEndingWith } from '../../types/program-files.js';

const native = process.env.PERF_CHECK_TEST_NATIVE === '1' ? await import('../native-fixture.js') : undefined;
const webhookRule = 'webhook-missing-idempotency-check';

const packages = {
  'node_modules/mongoose/index.d.ts': `
    export class Model<T> {
      static create(doc: object): Promise<unknown>;
      static findOne(filter: object): Promise<unknown>;
      static updateOne(filter: object, update: object): Promise<unknown>;
    }`,
  'models.ts': "import { Model } from 'mongoose';\nexport class Payment extends Model<unknown> {}",
  'node_modules/@nestjs/common/index.d.ts': `
    export declare function Module(metadata: object): ClassDecorator;
    export declare function Controller(path?: string | string[] | { path?: string | string[] }): ClassDecorator;
    export declare function Post(path?: string | string[]): MethodDecorator;
    export declare function Get(path?: string): MethodDecorator;
    export declare function Headers(name?: string): ParameterDecorator;
    export declare function Body(): ParameterDecorator;
    export declare function Req(): ParameterDecorator;`,
  'node_modules/@adonisjs/http-server/index.d.ts': `
    export declare class Router {
      post(pattern: string, handler: unknown): unknown;
      get(pattern: string, handler: unknown): unknown;
      group(register: () => void): RouteGroup;
    }
    interface RouteGroup {
      as(name: string): RouteGroup;
      prefix(pattern: string): RouteGroup;
    }`,
  // Subpath exports as the published packages declare them, so ESM projects resolve them too.
  'node_modules/@adonisjs/http-server/package.json': JSON.stringify({
    name: '@adonisjs/http-server',
    type: 'module',
    types: './index.d.ts',
  }),
  'node_modules/@adonisjs/core/package.json': JSON.stringify({
    name: '@adonisjs/core',
    type: 'module',
    exports: { './services/router': { types: './services/router.d.ts' } },
  }),
  'node_modules/@adonisjs/lucid/package.json': JSON.stringify({
    name: '@adonisjs/lucid',
    type: 'module',
    exports: { './orm': { types: './orm.d.ts' }, './services/db': { types: './services/db.d.ts' } },
  }),
  'node_modules/@adonisjs/core/services/router.d.ts': `
    import type { Router } from '@adonisjs/http-server';
    declare let router: Router;
    export { router as default };`,
  'node_modules/@adonisjs/lucid/orm.d.ts': `
    export interface LucidModel {
      new (): object;
      create(values: object): Promise<unknown>;
      firstOrCreate(search: object, save?: object): Promise<unknown>;
      updateOrCreate(search: object, update: object): Promise<unknown>;
      find(id: unknown): Promise<unknown>;
    }
    export declare const BaseModel: LucidModel;`,
  'node_modules/@adonisjs/lucid/services/db.d.ts': `
    declare const db: { rawQuery(sql: string, bindings?: unknown[]): Promise<unknown> };
    export { db as default };`,
  'node_modules/h3/index.d.ts': 'export declare function defineEventHandler(handler: unknown): unknown;',
};

function webhookFindings(fileName: string, files: FileMap) {
  const project = { ...packages, ...files };
  const findings = (program: ProgramAdapter, file: Parameters<typeof analyzeFile>[1]) =>
    analyzeFile(program, file).filter((finding) => finding.ruleId === webhookRule);
  if (native) return native.withNativeFixture(fileName, project, findings);
  return withProgram('', project, (program) => findings(program, sourceFileEndingWith(program, fileName)));
}

function webhookLines(fileName: string, files: FileMap): number[] {
  return webhookFindings(fileName, files).map((finding) => finding.line ?? 0);
}

// The complete route each finding names, so a wrong composition cannot pass a substring check.
function webhookRoutes(findings: readonly { message: string }[]): string[] {
  return findings.map((finding) => /Webhook route `([^`]+)`/.exec(finding.message)?.[1] ?? finding.message);
}

test('a Nest @Post webhook method that inserts is reported; GET methods and other controllers stay quiet', () => {
  const source = `import { Controller, Get, Post as HttpPost } from '@nestjs/common';
import { Payment } from './models';
@Controller('webhooks')
export class WebhooksController {
  @HttpPost('stripe')
  async stripe(body: { id: string }) {
    await Payment.create({ eventId: body.id });
  }
  @Get('stripe')
  async list() {
    await Payment.create({});
  }
}
@Controller({ path: 'billing' })
export class BillingController {
  @HttpPost('webhook')
  async hook(body: { id: string }) {
    const seen = await Payment.findOne({ eventId: body.id });
    if (!seen) await Payment.create({ eventId: body.id });
  }
  @HttpPost('orders')
  async order(body: { id: string }) {
    await Payment.create({ eventId: body.id });
  }
}`;
  assert.deepEqual(webhookLines('webhooks.controller.ts', { 'webhooks.controller.ts': source }), [7, 19]);
});

test('a Nest @Headers event-ID parameter is a stable claim key while generated ids stay unguarded', () => {
  const files = {
    'node_modules/drizzle-orm/index.d.ts': `export class PgTable { readonly eventId = {}; }
    export declare class PgDatabase {
      insert(table: unknown): {
        values(v: unknown): {
          onConflictDoNothing(opts: unknown): { returning(cols?: unknown): Promise<unknown[]> };
        };
      };
    }`,
    'db.ts': `import { PgDatabase, PgTable } from 'drizzle-orm';
    export const webhookEvents = new PgTable();
    export declare const db: PgDatabase;`,
    'header.controller.ts': `import { Body, Controller, Headers, Post } from '@nestjs/common';
    import { randomUUID } from 'crypto';
    import { db, webhookEvents } from './db';
    import { Payment } from './models';
    @Controller('webhooks')
    export class HeaderController {
      @Post('delivery')
      async delivery(@Headers('x-github-delivery') deliveryId: string, @Body() body: { accountId: string }) {
        const claimed = await db.insert(webhookEvents).values({ eventId: deliveryId, accountId: body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
        if (!claimed.length) return;
        await Payment.create({ eventId: deliveryId });
      }
      @Post('later-delivery')
      async laterDelivery(@Body() body: { accountId: string }, @Headers('x-github-delivery') deliveryId: string) {
        const claimed = await db.insert(webhookEvents).values({ eventId: deliveryId, accountId: body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
        if (!claimed.length) return;
        await Payment.create({ eventId: deliveryId });
      }
      @Post('generated')
      async generated(@Headers('x-github-delivery') deliveryId: string, @Body() body: { accountId: string }) {
        const claimed = await db.insert(webhookEvents).values({ eventId: randomUUID(), accountId: body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
        if (!claimed.length) return;
        await Payment.create({ eventId: deliveryId });
      }
      @Post('other-header-value')
      async otherHeader(@Headers('x-github-delivery') deliveryId: string, @Body() body: { accountId: string }) {
        const claimed = await db.insert(webhookEvents).values({ eventId: body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
        if (!claimed.length) return;
        await Payment.create({ eventId: deliveryId });
      }
    }`,
  };
  // The delivery ID is the claim key wherever the decorated parameter sits; a generated ID or an
  // account-scoped value is reported at the claim insert itself, because that insert cannot dedupe
  // a redelivery.
  assert.deepEqual(webhookLines('header.controller.ts', files), [21, 27]);
});

test('Nest-looking decorators that are not imported from @nestjs/common stay quiet', () => {
  const source = `import { Payment } from './models';
declare function Controller(path: string): ClassDecorator;
declare function Post(path?: string): MethodDecorator;
@Controller('webhooks')
export class WebhooksController {
  @Post('stripe')
  async stripe(body: { id: string }) {
    await Payment.create({ eventId: body.id });
  }
}`;
  assert.deepEqual(webhookLines('local.controller.ts', { 'local.controller.ts': source }), []);
});

test('a Next.js webhook route handler POST is reported; GET and non-webhook routes stay quiet', () => {
  const route = `import { Payment } from '../../../../models';
export async function POST(request: Request) {
  const event = (await request.json()) as { id: string };
  await Payment.create({ eventId: event.id });
  return new Response(null);
}
export async function GET() {
  await Payment.create({});
  return new Response(null);
}`;
  assert.deepEqual(
    webhookLines('app/api/webhooks/stripe/route.ts', { 'app/api/webhooks/stripe/route.ts': route }),
    [4],
  );
  assert.deepEqual(webhookLines('app/api/orders/new/route.ts', { 'app/api/orders/new/route.ts': route }), []);
});

test('a Next.js pages API webhook is reported', () => {
  const handler = `import { Payment } from '../../../models';
export default async function handler(req: { body: { id: string } }) {
  await Payment.create({ eventId: req.body.id });
}`;
  assert.deepEqual(webhookLines('pages/api/webhooks/paddle.ts', { 'pages/api/webhooks/paddle.ts': handler }), [3]);
  assert.deepEqual(webhookLines('pages/api/orders/paddle.ts', { 'pages/api/orders/paddle.ts': handler }), []);
});

test('a Remix webhook action is reported; its loader stays quiet', () => {
  const source = `import { Payment } from '../../models';
export async function loader() {
  await Payment.create({});
  return null;
}
export const action = async ({ request }: { request: Request }) => {
  const event = (await request.json()) as { id: string };
  await Payment.create({ eventId: event.id });
  return null;
};`;
  assert.deepEqual(
    webhookLines('app/routes/api.webhooks.stripe.ts', { 'app/routes/api.webhooks.stripe.ts': source }),
    [8],
  );
  assert.deepEqual(webhookLines('app/routes/api.orders.ts', { 'app/routes/api.orders.ts': source }), []);
});

test('a SvelteKit webhook POST endpoint is reported, including a handler exported by name', () => {
  const source = `import { Payment } from '../../../../../models';
async function receive({ request }: { request: Request }) {
  const event = (await request.json()) as { id: string };
  await Payment.create({ eventId: event.id });
  return new Response(null);
}
export const POST = receive;
export const GET = async () => {
  await Payment.create({});
  return new Response(null);
};`;
  const file = 'src/routes/api/webhooks/stripe/+server.ts';
  assert.deepEqual(webhookLines(file, { [file]: source }), [4]);
});

test('a Nuxt webhook event handler is reported for POST and method-less files only', () => {
  const source = `import { Payment } from '../../../models';
declare function defineEventHandler(handler: unknown): unknown;
declare function readBody(event: unknown): Promise<{ id: string }>;
export default defineEventHandler(async (event) => {
  const body = await readBody(event);
  await Payment.create({ eventId: body.id });
});`;
  const objectForm = source
    .replace('defineEventHandler(async (event) => {', 'defineEventHandler({ handler: async (event) => {')
    .replace('});', '} });');
  assert.deepEqual(
    webhookLines('server/api/webhooks/stripe.post.ts', { 'server/api/webhooks/stripe.post.ts': source }),
    [6],
  );
  assert.deepEqual(webhookLines('server/api/webhooks/paddle.ts', { 'server/api/webhooks/paddle.ts': objectForm }), [6]);
  assert.deepEqual(
    webhookLines('server/api/webhooks/stripe.get.ts', { 'server/api/webhooks/stripe.get.ts': source }),
    [],
  );
  assert.deepEqual(webhookLines('server/api/orders.post.ts', { 'server/api/orders.post.ts': source }), []);
});

test('an atomic claim in a file-routed webhook keeps it quiet', () => {
  const source = `import { Payment } from '../../../../models';
export async function POST(request: Request) {
  const event = (await request.json()) as { id: string };
  await Payment.updateOne({ eventId: event.id }, { status: 'paid' });
  return new Response(null);
}`;
  assert.deepEqual(
    webhookLines('app/api/webhooks/stripe/route.ts', { 'app/api/webhooks/stripe/route.ts': source }),
    [],
  );
});

test('an AdonisJS webhook route is reported at the route that names an inserting controller action', () => {
  const controller = `import { BaseModel } from '@adonisjs/lucid/orm';
class Payment extends BaseModel {}
export default class WebhooksController {
  async stripe({ request }: { request: { body(): { id: string } } }) {
    await Payment.create({ eventId: request.body().id });
  }
  async handle({ request }: { request: { body(): { id: string } } }) {
    await Payment.create({ eventId: request.body().id });
  }
  async status({ request }: { request: { body(): { id: string } } }) {
    await Payment.find(request.body().id);
  }
}`;
  const routes = `import router from '@adonisjs/core/services/router';
import { Payment } from '../models';
import WebhooksController from '../app/controllers/webhooks_controller';
const LazyWebhooks = () => import('../app/controllers/webhooks_controller.js');
router.post('/webhooks/stripe', [WebhooksController, 'stripe']);
router.post('/webhooks/lazy', [LazyWebhooks, 'stripe']);
router.post('/webhooks/default', [() => import('../app/controllers/webhooks_controller.js')]);
router.post('/webhooks/status', [WebhooksController, 'status']);
router.post('/orders', [WebhooksController, 'stripe']);
router.get('/webhooks/stripe', [WebhooksController, 'stripe']);
router.post('/webhooks/inline', async () => {
  await Payment.create({});
});`;
  const files = { 'app/controllers/webhooks_controller.ts': controller, 'start/routes.ts': routes };
  assert.deepEqual(webhookLines('start/routes.ts', files), [5, 6, 7, 12]);
  assert.deepEqual(webhookLines('app/controllers/webhooks_controller.ts', files), []);
});

test('a router.post on an untyped object stays quiet for controller tuples', () => {
  const controller = `import { Payment } from '../../models';
export default class WebhooksController {
  async stripe() {
    await Payment.create({});
  }
}`;
  const routes = `import WebhooksController from '../app/controllers/webhooks_controller';
const router = { post(pattern: string, handler: unknown) { return [pattern, handler]; } };
router.post('/webhooks/stripe', [WebhooksController, 'stripe']);`;
  const files = { 'app/controllers/webhooks_controller.ts': controller, 'start/routes.ts': routes };
  assert.deepEqual(webhookLines('start/routes.ts', files), []);
});

test('an AdonisJS lazy controller loaded through the #controllers import map is reported at the route', () => {
  const controller = `import { BaseModel } from '@adonisjs/lucid/orm';
class Payment extends BaseModel {}
export default class StripeWebhooksController {
  async handle({ request }: { request: { body(): { id: string } } }) {
    await Payment.create({ eventId: request.body().id });
  }
}`;
  const routes = `import router from '@adonisjs/core/services/router';
const StripeWebhooksController = () => import('#controllers/stripe_webhooks_controller');
router.post('/webhooks/stripe', [StripeWebhooksController]);
router.post('/payments', [StripeWebhooksController]);`;
  const files = {
    // The `imports` map an AdonisJS app ships in package.json.
    'package.json': JSON.stringify({ type: 'module', imports: { '#controllers/*': './app/controllers/*.js' } }),
    'app/controllers/stripe_webhooks_controller.ts': controller,
    'start/routes.ts': routes,
  };
  assert.deepEqual(webhookLines('start/routes.ts', files), [3]);
});

test('pathless route groups do not make a file route a webhook', () => {
  const route = `import { Payment } from '../../../../models';
export async function POST(request: Request) {
  const event = (await request.json()) as { id: string };
  await Payment.create({ eventId: event.id });
  return new Response(null);
}`;
  const nextGroup = 'app/(webhooks)/api/orders/route.ts';
  const svelteGroup = 'src/routes/(webhooks)/api/orders/+server.ts';
  const remixLayout = 'app/routes/_webhooks.orders.ts';
  const remixAction = route.replace('export async function POST', 'export async function action');
  assert.deepEqual(webhookLines(nextGroup, { [nextGroup]: route }), []);
  assert.deepEqual(webhookLines(svelteGroup, { [svelteGroup]: route }), []);
  assert.deepEqual(webhookLines(remixLayout, { [remixLayout]: remixAction }), []);
  const nextInGroup = 'app/(billing)/api/webhooks/route.ts';
  assert.deepEqual(webhookLines(nextInGroup, { [nextInGroup]: route }), [4]);
});

test('a Nuxt handler held in a variable and exported by name is reported', () => {
  const source = `import { Payment } from '../../../models';
declare function defineEventHandler(handler: unknown): unknown;
const handler = defineEventHandler(async () => {
  await Payment.create({});
});
export default handler;`;
  assert.deepEqual(
    webhookLines('server/api/webhooks/stripe.post.ts', { 'server/api/webhooks/stripe.post.ts': source }),
    [4],
  );
});

test('Adonis group paths include literal prefixes on the same router', () => {
  const source = `import router from '@adonisjs/core/services/router';
import { Router } from '@adonisjs/http-server';
import { Payment } from './models';
const otherRouter = new Router();
router.group(() => {
  router.group(() => {
    router.post('/stripe', async () => { await Payment.create({}); });
    otherRouter.post('/stripe', async () => { await Payment.create({}); });
  }).as('incoming').prefix('/webhooks');
}).prefix('/billing');
router.group(() => { router.post('/stripe', async () => { await Payment.create({}); }); }).prefix('/orders');
router.post('/stripe', async () => { await Payment.create({}); });`;
  const findings = webhookFindings('routes.ts', { 'routes.ts': source });
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [7],
  );
  assert.deepEqual(webhookRoutes(findings), ['/billing/webhooks/stripe']);
});

test('Express router registration follows a literal mount in the mounting file', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, handler: () => void): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'incoming.ts': `import { Router } from 'express';
import { Payment } from './models';
export const incoming = Router();
export const orders = Router();
incoming.post('/stripe', async () => { await Payment.create({}); });
orders.post('/stripe', async () => { await Payment.create({}); });`,
    'main.ts': `import express from 'express';
import { incoming, orders } from './incoming';
const app = express();
app.use('/billing/webhooks', incoming);
app.use('/orders', orders);
const local = { use: (..._arguments: unknown[]) => {} };
local.use('/webhooks', orders);`,
  };
  const findings = webhookFindings('main.ts', files);
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [4],
  );
  assert.deepEqual(webhookRoutes(findings), ['/billing/webhooks/stripe']);
});

test('Nest RouterModule prefixes belong to controllers of the registered module and its children', () => {
  const files = {
    'node_modules/@nestjs/core/index.d.ts':
      'export declare class RouterModule { static register(routes: unknown[]): unknown; }',
    'billing.module.ts': `import { Controller, Get, Module, Post } from '@nestjs/common';
import { Payment } from './models';
@Controller('billing')
class Billing {
  @Post('stripe')
  async receive() { await Payment.create({}); }
  @Get('stripe')
  async list() { await Payment.create({}); }
}
@Controller('orders')
class Unregistered {
  @Post()
  async receive() { await Payment.create({}); }
}
@Module({ controllers: [Billing] })
export class BillingModule {}`,
    'main.ts': `import { Module } from '@nestjs/common';
import { RouterModule as Routes } from '@nestjs/core';
import { BillingModule } from './billing.module';
@Module({})
class EventModule {}
const prefix = 'webhooks';
Routes.register([{ path: prefix, module: BillingModule }]);
@Module({
  imports: [
    EventModule,
    BillingModule,
    Routes.register([{ path: prefix, module: EventModule, children: [{ path: 'incoming', module: BillingModule }] }]),
  ],
})
class Root {}`,
  };
  const findings = webhookFindings('main.ts', files);
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [12],
  );
  assert.deepEqual(webhookRoutes(findings), ['/webhooks/incoming/billing/stripe']);
});

test('multiple Adonis prefixes prepend in reverse call order', () => {
  const source = `import router from '@adonisjs/core/services/router';
import { Payment } from './models';
router.group(() => {
  router.post('/stripe', async () => { await Payment.create({}); });
}).prefix('/webhooks').prefix('/v1');`;
  const findings = webhookFindings('routes.ts', { 'routes.ts': source });
  assert.equal(findings.length, 1);
  assert.deepEqual(webhookRoutes(findings), ['/v1/webhooks/stripe']);
});

test('Express mounted webhook routes include earlier middleware and literal callback arrays', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'main.ts': `import express, { Router } from 'express';
import { Payment } from './models';
const app = express();
const early = Router(), grouped = Router();
early.post('/stripe', async () => { await Payment.create({}); }, () => {});
grouped.post('/paddle', [(_req: unknown, _res: unknown, next: () => void) => next(), [async () => { await Payment.create({}); }]]);
app.use('/webhooks', early);
app.use('/webhooks', grouped);`,
  };
  const findings = webhookFindings('main.ts', files);
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [7, 8],
  );
});

test('an unreachable callback packed in an array does not report its insert', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'main.ts': `import express, { Router } from 'express';
import { Payment } from './models';
const app = express();
const router = Router();
router.post('/stripe', [async (_req: unknown, _res: unknown) => {}, async () => { await Payment.create({}); }]);
app.use('/webhooks', router);
app.post('/webhooks/direct-array', [async () => {}, async () => { await Payment.create({}); }]);`,
  };
  // A callback Express cannot pass `next` to never advances a route, so the inserts after it never run.
  assert.deepEqual(webhookLines('main.ts', files), []);
});

test('Nest recognizes a namespace import for RouterModule in module metadata', () => {
  const files = {
    'node_modules/@nestjs/core/index.d.ts':
      'export declare class RouterModule { static register(routes: unknown[]): unknown; }',
    'main.ts': `import { Controller, Module, Post } from '@nestjs/common';
import * as NestCore from '@nestjs/core';
import { Payment } from './models';
@Controller('billing')
class Billing {
  @Post('stripe')
  async receive() { await Payment.create({}); }
}
@Module({ controllers: [Billing] })
class BillingModule {}
@Module({ imports: [BillingModule, NestCore.RouterModule.register([{ path: 'webhooks', module: BillingModule }])] })
class Root {}
const fake = { RouterModule: { register: (term: unknown) => term } };
@Module({ imports: [fake.RouterModule.register([{ path: 'webhooks', module: BillingModule }])] })
class Lookalike {}`,
  };
  const findings = webhookFindings('main.ts', files);
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [11],
  );
});

test('Express mounted webhooks follow assigned registrations, path arrays and property callbacks', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string | string[], ...handlers: unknown[]): this;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'main.ts': `import express, { Router } from 'express';
import { Payment } from './models';
const app = express();
const assignedRouter = Router(), arrayRouter = Router(), objectRouter = Router();
const assigned = assignedRouter.post('/stripe', async () => { await Payment.create({}); });
arrayRouter.post(['/paddle'], async () => { await Payment.create({}); });
const actions = { async receive() { await Payment.create({}); } };
objectRouter.post('/stripe', actions.receive);
app.use('/webhooks', assignedRouter);
app.use('/webhooks', arrayRouter);
app.use('/webhooks', objectRouter);`,
  };
  assert.deepEqual(webhookLines('main.ts', files), [9, 10, 11]);
});

test('Express mounted webhooks follow default-exported and array-mounted routers', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'incoming.ts': `import { Router } from 'express';
import { Payment } from './models';
const incoming = Router();
incoming.post('/stripe', async () => { await Payment.create({}); });
export default incoming;`,
    'main.ts': `import express, { Router } from 'express';
import incoming from './incoming';
import { Payment } from './models';
const app = express();
const router = Router();
router.post('/paddle', async () => { await Payment.create({}); });
app.use('/webhooks', incoming);
app.use('/webhooks', [() => {}, [router]]);`,
  };
  assert.deepEqual(webhookLines('main.ts', files), [7, 8]);
});

test('Nest mounted controllers follow shorthand array bindings', () => {
  const files = {
    'node_modules/@nestjs/core/index.d.ts':
      'export declare class RouterModule { static register(routes: unknown[]): unknown; }',
    'main.ts': `import { Controller, Module, Post } from '@nestjs/common';
import { RouterModule } from '@nestjs/core';
import { Payment } from './models';
@Controller('billing')
class Billing {
  @Post('stripe')
  async receive() { await Payment.create({}); }
}
const controllers = [Billing];
@Module({ controllers })
class BillingModule {}
@Module({ imports: [BillingModule, RouterModule.register([{ path: 'webhooks', module: BillingModule }])] })
class Root {}`,
  };
  assert.deepEqual(webhookLines('main.ts', files), [12]);
  const beforeMetadata = files['main.ts'].replace(
    '@Module({ controllers })',
    'controllers.length = 0;\n@Module({ controllers })',
  );
  const afterMetadata = files['main.ts'].replace(
    'class BillingModule {}',
    'class BillingModule {}\ncontrollers.length = 0;',
  );
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': beforeMetadata }), []);
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': afterMetadata }), []);
});

test('Nest uses the last flattened registration for a repeated module', () => {
  const files = {
    'node_modules/@nestjs/core/index.d.ts':
      'export declare class RouterModule { static register(routes: unknown[]): unknown; }',
    'billing.ts': `import { Controller, Module, Post } from '@nestjs/common';
import { Payment } from './models';
@Controller('billing')
class Billing {
  @Post('stripe')
  async receive() { await Payment.create({}); }
}
@Module({ controllers: [Billing] })
export class BillingModule {}`,
  };
  const root = (paths: string) => `import { Module } from '@nestjs/common';
import { RouterModule } from '@nestjs/core';
import { BillingModule } from './billing';
@Module({ imports: [BillingModule, RouterModule.register([${paths}])] })
class Root {}`;

  const overwritten = root(
    "{ path: 'webhooks', children: [{ path: 'events', module: BillingModule }] }, { path: 'orders', module: BillingModule }",
  );
  const effective = root("{ path: 'orders', module: BillingModule }, { path: 'webhooks', module: BillingModule }");
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': overwritten }), []);
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': effective }), [4]);
  const empty = root("{ path: 'webhooks', module: BillingModule }, { path: '', module: BillingModule }");
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': empty }), [4]);
  const nestedEmpty = root(
    "{ path: 'orders', module: BillingModule }, { path: 'webhooks', children: [{ path: '', module: BillingModule }] }",
  );
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': nestedEmpty }), []);
  const unresolved = root(
    "{ path: 'webhooks', module: BillingModule }, { path: dynamic, module: BillingModule }",
  ).replace('@Module', 'declare const dynamic: string;\n@Module');
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': unresolved }), []);
});

test('Express mounted webhooks leave a property callback quiet after an earlier reassignment', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'main.ts': `import express, { Router } from 'express';
import { Payment } from './models';
const app = express();
const router = Router();
const actions = { async receive() { await Payment.create({}); } };
actions.receive = async () => {};
router.post('/stripe', actions.receive);
app.use('/webhooks', router);`,
  };
  assert.deepEqual(webhookLines('main.ts', files), []);
  const aliasMutation = files['main.ts'].replace(
    'actions.receive = async () => {};',
    'const alias = actions; alias.receive = async () => {};',
  );
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': aliasMutation }), []);
  const earlierArgument = files['main.ts']
    .replace('actions.receive = async () => {};\n', '')
    .replace(
      "router.post('/stripe', actions.receive)",
      "router.post('/stripe', (actions.receive = async () => {}), actions.receive)",
    );
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': earlierArgument }), []);
});

test('Express named mounted callbacks keep local binding changes out of findings', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'main.ts': `import express, { Router } from 'express';
import { Payment } from './models';
const app = express();
const stable = Router(), mutable = Router();
async function stableHandler() { await Payment.create({}); }
async function mutableHandler() { await Payment.create({}); }
mutableHandler = async () => {};
stable.post('/stripe', stableHandler);
mutable.post('/stripe', mutableHandler);
app.use('/webhooks', stable);
app.use('/webhooks', mutable);`,
  };
  assert.deepEqual(webhookLines('main.ts', files), [10]);
  const declaration = 'async function stableHandler() { await Payment.create({}); }';
  const hoisted = files['main.ts'].replace(declaration + '\n', '') + '\n' + declaration;
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': hoisted }), [9]);
  const changedBeforeDeclaration = files['main.ts'].replace(
    declaration,
    'stableHandler = async () => {};\n' + declaration,
  );
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': changedBeforeDeclaration }), []);
});

test('Express imported named callbacks ignore handlers reassigned in their exporting module', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'handlers.ts': `import { Payment } from './models';
export async function stableHandler() { await Payment.create({}); }
export async function mutableHandler() { await Payment.create({}); }
mutableHandler = async () => {};`,
    'main.ts': `import express, { Router } from 'express';
import { mutableHandler, stableHandler } from './handlers';
const app = express();
const stable = Router(), mutable = Router();
stable.post('/stripe', stableHandler);
mutable.post('/stripe', mutableHandler);
app.use('/webhooks', stable);
app.use('/webhooks', mutable);`,
  };
  assert.deepEqual(webhookLines('main.ts', files), [7]);
});

test('Nest RouterModule resolves shorthand module bindings, requires loaded modules, and resolves registration conflicts', () => {
  const files = {
    'node_modules/@nestjs/core/index.d.ts':
      'export declare class RouterModule { static register(routes: unknown[]): unknown; }',
    'billing.ts': `import { Controller, Module, Post } from '@nestjs/common';
import { Payment } from './models';
@Controller('billing')
class Billing {
  @Post('stripe')
  async receive() { await Payment.create({}); }
}
@Module({ controllers: [Billing] })
export class BillingModule {}`,
  };
  const notLoaded = `import { Module } from '@nestjs/common';
import { RouterModule } from '@nestjs/core';
import { BillingModule } from './billing';
@Module({ imports: [RouterModule.register([{ path: 'webhooks', module: BillingModule }])] })
class Root {}`;
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': notLoaded }), []);

  const shorthandOverride = `import { Module } from '@nestjs/common';
import { RouterModule } from '@nestjs/core';
import { BillingModule } from './billing';
const module = BillingModule;
@Module({
  imports: [
    BillingModule,
    RouterModule.register([{ path: 'webhooks', module: BillingModule }, { path: 'orders', module }]),
  ],
})
class Root {}`;
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': shorthandOverride }), []);

  const sameModuleConflict = `import { Module } from '@nestjs/common';
import { RouterModule } from '@nestjs/core';
import { BillingModule } from './billing';
@Module({
  imports: [
    BillingModule,
    RouterModule.register([{ path: 'webhooks/v1', module: BillingModule }]),
    RouterModule.register([{ path: 'webhooks/v2', module: BillingModule }]),
  ],
})
class Root {}`;
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': sameModuleConflict }), [8]);

  const crossModuleConflict = `import { Module } from '@nestjs/common';
import { RouterModule } from '@nestjs/core';
import { BillingModule } from './billing';
@Module({ imports: [BillingModule, RouterModule.register([{ path: 'webhooks/v1', module: BillingModule }])] })
class AppA {}
@Module({ imports: [BillingModule, RouterModule.register([{ path: 'webhooks/v2', module: BillingModule }])] })
class AppB {}`;
  assert.deepEqual(webhookLines('main.ts', { ...files, 'main.ts': crossModuleConflict }), []);
});

test('Express callback checks ignore hoisted mutations, getters, destructuring writes, and guarded middleware', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'node_modules/drizzle-orm/index.d.ts': `export class PgTable { readonly eventId = {}; }
export declare class PgDatabase {
  insert(table: unknown): {
    values(v: unknown): {
      onConflictDoNothing(opts: unknown): {
        returning(): Promise<unknown[]>;
      };
    };
  };
}`,
    'db.ts': `import { PgDatabase, PgTable } from 'drizzle-orm';
export const events = new PgTable();
export declare const db: PgDatabase;`,
    'handlers.ts': `import { Payment } from './models';
export async function stableHandler() { await Payment.create({}); }
export async function destructuredHandler() { await Payment.create({}); }
({ destructuredHandler } = { destructuredHandler: async () => {} });`,
    'main.ts': `import express, { Router } from 'express';
import { Payment } from './models';
import { db, events } from './db';
import { destructuredHandler, stableHandler } from './handlers';
const app = express();
const rHoisted = Router(), rGetter = Router(), rDestructured = Router(), rGuarded = Router(), rStable = Router();
async function hoistedTarget() { await Payment.create({}); }
replace();
rHoisted.post('/stripe', hoistedTarget);
function replace() { hoistedTarget = async () => {}; }
const actions = { get receive() { void Payment.create({}); return () => {}; } };
rGetter.post('/stripe', actions.receive);
rDestructured.post('/stripe', destructuredHandler);
async function claimMiddleware(req: { id: string }) {
  const claimed = await db.insert(events).values({ eventId: req.id }).onConflictDoNothing({ target: events.eventId }).returning();
  if (!claimed.length) return;
}
rGuarded.post('/stripe', claimMiddleware, async () => { await Payment.create({}); });
rStable.post('/stripe', stableHandler);
app.use('/webhooks', rHoisted);
app.use('/webhooks', rGetter);
app.use('/webhooks', rDestructured);
app.use('/webhooks', rGuarded);
app.use('/webhooks', rStable);`,
  };
  assert.deepEqual(webhookLines('main.ts', files), [24]);
});

test('Adonis grouped webhook route preserves group prefix when route path already contains webhook', () => {
  const files = {
    'main.ts': `import router from '@adonisjs/core/services/router';
import { Payment } from './models';
router.group(() => {
  router.post('/webhooks', async () => { await Payment.create({}); });
}).prefix('/api/v1');`,
  };
  const findings = webhookFindings('main.ts', files);
  assert.equal(findings.length, 1);
  assert.deepEqual(webhookRoutes(findings), ['/api/v1/webhooks']);
});

test('a leading underscore is a URL segment in SvelteKit, pathless only in Remix', () => {
  const route = `import { Payment } from '../../../../../models';
export async function POST(request: Request) {
  const event = (await request.json()) as { id: string };
  await Payment.create({ eventId: event.id });
  return new Response(null);
}`;
  const svelte = 'src/routes/api/_webhooks/stripe/+server.ts';
  const remix = 'app/routes/_webhooks.stripe.ts';
  assert.deepEqual(webhookLines(svelte, { [svelte]: route }), [4]);
  const remixAction = route
    .replace('../../../../../models', '../../models')
    .replace('export async function POST', 'export async function action');
  assert.deepEqual(webhookLines(remix, { [remix]: remixAction }), []);
  // The same Remix module outside a pathless layout is a webhook, so the quiet result comes from the layout.
  const remixWebhook = 'app/routes/webhooks.stripe.ts';
  assert.deepEqual(webhookLines(remixWebhook, { [remixWebhook]: remixAction }), [4]);
});

test('Nest array, object and constant paths are reported when any joined path names a webhook', () => {
  const source = `import { Controller, Post } from '@nestjs/common';
import { Payment } from './models';
const WEBHOOKS = 'webhooks';
const ROUTES = { hooks: 'billing-webhooks', orders: 'orders' } as const;
const PATHS = ['payments', WEBHOOKS];
@Controller(['payments', 'webhooks'])
export class ArrayController {
  @Post('stripe')
  async stripe(body: { id: string }) {
    await Payment.create({ eventId: body.id });
  }
}
@Controller({ path: ['billing'] })
export class BillingController {
  @Post(['stripe', 'stripe-webhook'])
  async stripe(body: { id: string }) {
    await Payment.create({ eventId: body.id });
  }
  @Post(['orders', 'refunds'])
  async order(body: { id: string }) {
    await Payment.create({ eventId: body.id });
  }
}
@Controller(WEBHOOKS)
export class ConstantController {
  @Post(ROUTES.hooks)
  async stripe(body: { id: string }) {
    await Payment.create({ eventId: body.id });
  }
}
@Controller(PATHS)
export class ConstantArrayController {
  @Post()
  async stripe(body: { id: string }) {
    await Payment.create({ eventId: body.id });
  }
}
@Controller(['payments', ROUTES.orders])
export class OrdersController {
  @Post('stripe')
  async stripe(body: { id: string }) {
    await Payment.create({ eventId: body.id });
  }
}`;
  assert.deepEqual(webhookLines('paths.controller.ts', { 'paths.controller.ts': source }), [10, 17, 28, 35]);
});

test('a file route that exports its handler by specifier, re-export or import is reported', () => {
  const handler = `import { Payment } from '../models';
export async function receive(request: Request) {
  const event = (await request.json()) as { id: string };
  await Payment.create({ eventId: event.id });
  return new Response(null);
}
export async function status() {
  return new Response(null);
}`;
  const local = `import { Payment } from '../../../../models';
async function receive(request: Request) {
  const event = (await request.json()) as { id: string };
  await Payment.create({ eventId: event.id });
  return new Response(null);
}
export { receive as POST };`;
  const reexport = "export { receive as POST, status as GET } from '../../../../lib/stripe';";
  const imported = "import { receive } from '../../../../lib/stripe';\n\nexport const POST = receive;";
  const remix = "export { receive as action } from '../../lib/stripe';";
  const quiet = "export { status as POST } from '../../../../lib/stripe';";
  const files = {
    'lib/stripe.ts': handler,
    'app/api/webhooks/local/route.ts': local,
    'app/api/webhooks/reexport/route.ts': reexport,
    'app/api/webhooks/imported/route.ts': imported,
    'app/routes/api.webhooks.stripe.ts': remix,
    'app/api/webhooks/status/route.ts': quiet,
    'app/api/orders/route.ts': reexport.replaceAll('../../../../', '../../../'),
  };
  assert.deepEqual(webhookLines('app/api/webhooks/local/route.ts', files), [4]);
  assert.deepEqual(webhookLines('app/api/webhooks/reexport/route.ts', files), [1]);
  assert.deepEqual(webhookLines('app/api/webhooks/imported/route.ts', files), [3]);
  assert.deepEqual(webhookLines('app/routes/api.webhooks.stripe.ts', files), [1]);
  assert.deepEqual(webhookLines('app/api/webhooks/status/route.ts', files), []);
  assert.deepEqual(webhookLines('app/api/orders/route.ts', files), []);
  assert.deepEqual(webhookLines('lib/stripe.ts', files), []);
});

test('Nuxt shorthand and method handlers and a renamed defineEventHandler import are reported', () => {
  const shorthand = `import { Payment } from '../../../models';
declare function defineEventHandler(handler: unknown): unknown;
const handler = async () => {
  await Payment.create({});
};
export default defineEventHandler({ handler });`;
  const method = `import { Payment } from '../../../models';
declare function defineEventHandler(handler: unknown): unknown;
export default defineEventHandler({
  async handler() {
    await Payment.create({});
  },
});`;
  const renamed = `import { defineEventHandler as handle } from 'h3';
import { Payment } from '../../../models';
export default handle(async () => {
  await Payment.create({});
});`;
  const other = `import { Payment } from '../../../models';
declare function handle(handler: unknown): unknown;
export default handle(async () => {
  await Payment.create({});
});`;
  const files = {
    'server/api/webhooks/shorthand.post.ts': shorthand,
    'server/api/webhooks/method.post.ts': method,
    'server/api/webhooks/renamed.post.ts': renamed,
    'server/api/webhooks/other.post.ts': other,
  };
  assert.deepEqual(webhookLines('server/api/webhooks/shorthand.post.ts', files), [4]);
  assert.deepEqual(webhookLines('server/api/webhooks/method.post.ts', files), [5]);
  assert.deepEqual(webhookLines('server/api/webhooks/renamed.post.ts', files), [4]);
  assert.deepEqual(webhookLines('server/api/webhooks/other.post.ts', files), []);
});

test('a Nuxt webhook path does not make a factory from another module a route handler', () => {
  const route = 'server/api/webhooks/stripe.post.ts';
  const source = `import { defineEventHandler as configure } from '../../../other';
import { Payment } from '../../../models';
export default configure(async () => {
  await Payment.create({});
});`;
  const other = 'export function defineEventHandler(configure: () => unknown) { return { configure }; }';
  assert.deepEqual(webhookLines(route, { [route]: source, 'other.ts': other }), []);
});

test('Lucid firstOrCreate, updateOrCreate and raw INSERT queries count as webhook inserts', () => {
  const routes = `import router from '@adonisjs/core/services/router';
import db from '@adonisjs/lucid/services/db';
import { BaseModel } from '@adonisjs/lucid/orm';
class Payment extends BaseModel {}
router.post('/webhooks/first', async () => {
  await Payment.firstOrCreate({ eventId: 'evt' }, { status: 'paid' });
});
router.post('/webhooks/update', async () => {
  await Payment.updateOrCreate({ eventId: 'evt' }, { status: 'paid' });
});
router.post('/webhooks/raw', async () => {
  await db.rawQuery('INSERT INTO payments (event_id) VALUES (?)', ['evt']);
});
router.post('/webhooks/claimed', async () => {
  await db.rawQuery('INSERT INTO events (event_id) VALUES (?) ON CONFLICT (event_id) DO NOTHING', ['evt']);
});
router.post('/webhooks/claimed-but-continues', async () => {
  await db.rawQuery('INSERT INTO events (event_id) VALUES (?) ON CONFLICT (event_id) DO NOTHING', ['evt']);
  await Payment.create({ eventId: 'evt' });
});
router.post('/webhooks/read', async () => {
  await db.rawQuery('SELECT * FROM payments WHERE event_id = ?', ['evt']);
  await Payment.find('evt');
});`;
  assert.deepEqual(webhookLines('start/routes.ts', { 'start/routes.ts': routes }), [6, 9, 12, 19]);
});
test('Nest decorator options accept quoted and const shorthand paths', () => {
  const source = `import { Controller, Post } from '@nestjs/common';
import { Payment } from './models';
const path = ['outbound', 'webhooks'];
@Controller({ path })
class BatchReceiver {
  @Post('receive')
  async receive() { await Payment.create({}); }
}
@Controller({ 'path': 'webhooks' })
class QuotedReceiver {
  @Post('receive')
  async receive() { await Payment.create({}); }
}`;
  assert.deepEqual(webhookLines('controllers.ts', { 'controllers.ts': source }), [7, 12]);
});

test('Nuxt quoted handlers are followed and a local runtime factory with the same name is ignored', () => {
  const filename = 'server/api/webhooks/record.post.ts';
  const imported = `import { defineEventHandler } from 'h3';
import { Payment } from '../../../models';
export default defineEventHandler({ 'handler': async () => { await Payment.create({}); } });`;
  const local = `import { Payment } from '../../../models';
function defineEventHandler(handler: () => unknown) { return { handler }; }
export default defineEventHandler(async () => { await Payment.create({}); });`;
  assert.deepEqual(webhookLines(filename, { [filename]: local }), []);
  assert.deepEqual(webhookLines(filename, { [filename]: imported }), [3]);
});

test('Nest paths and Nuxt file handlers follow long static aliases and stop on cycles', () => {
  const controller = `import { Controller, Post } from '@nestjs/common';
import { Payment } from './models';
const path = ['operations', 'webhooks'];
const first = path;
const second = first;
const third = second;
const fourth = third;
const fifth = fourth;
const cycleStart = cycleEnd;
const cycleEnd = cycleStart;
@Controller(fifth)
class Receiver {
  @Post('receive')
  async receive() { await Payment.create({}); }
}
@Controller(cycleStart)
class Unknown {
  @Post('receive')
  async receive() { await Payment.create({}); }
}`;
  const filename = 'server/api/webhooks/record.post.ts';
  const route = `import { Payment } from '../../../models';
const handler = async () => { await Payment.create({}); };
const first = handler;
const second = first;
const third = second;
const fourth = third;
const fifth = fourth;
const cycleStart = cycleEnd;
const cycleEnd = cycleStart;
export default fifth;`;
  assert.deepEqual(webhookLines('controllers.ts', { 'controllers.ts': controller }), [14]);
  assert.deepEqual(webhookLines(filename, { [filename]: route }), [2]);
  assert.deepEqual(
    webhookLines(filename, { [filename]: route.replace('export default fifth', 'export default cycleStart') }),
    [],
  );
});

test('Next.js private folders do not register webhooks while public routes do', () => {
  const privateRoute = 'app/api/_webhooks/stripe/route.ts';
  const privateParent = 'app/_internal/api/webhooks/route.ts';
  const publicRoute = 'app/api/webhooks/stripe/route.ts';
  const module = `import { Payment } from './models';
export async function POST() { await Payment.create({}); }`;
  const files = {
    [privateRoute]: module,
    [privateParent]: module,
    [publicRoute]: module,
    'app/api/_webhooks/stripe/models.ts': packages['models.ts'],
    'app/_internal/api/webhooks/models.ts': packages['models.ts'],
    'app/api/webhooks/stripe/models.ts': packages['models.ts'],
  };
  assert.deepEqual(webhookLines(privateRoute, files), []);
  assert.deepEqual(webhookLines(privateParent, files), []);
  assert.deepEqual(webhookLines(publicRoute, files), [2]);
});

test('Nest resolves a readonly path tuple exported through a constant alias', () => {
  const source = `import { Controller, Post } from '@nestjs/common';
import { PATHS, OTHER, EDITABLE } from './paths';
import { Payment } from './models';
@Controller(PATHS)
class ImportedWebhook {
  @Post('stripe')
  async receive() { await Payment.create({}); }
}
@Controller(OTHER)
class Unrelated {
  @Post('stripe')
  async receive() { await Payment.create({}); }
}
EDITABLE.splice(0, 1, 'billing');
@Controller(EDITABLE)
class Edited {
  @Post('stripe')
  async receive() { await Payment.create({}); }
}`;
  const routePaths = `const webhookPaths = ['payments', 'webhooks'] as const;
export const PATHS = webhookPaths;
export const OTHER = ['orders'] as const;
export const EDITABLE = ['webhooks'];`;
  assert.deepEqual(webhookLines('controllers.ts', { 'controllers.ts': source, 'paths.ts': routePaths }), [7]);
});

test('Lucid raw conflict clauses cannot protect an event ID freshly generated by SQL', () => {
  const source = `import router from '@adonisjs/core/services/router';
import db from '@adonisjs/lucid/services/db';
router.post('/webhooks/generated', async () => {
  await db.rawQuery('INSERT INTO events (event_id) VALUES (gen_random_uuid()) ON CONFLICT (event_id) DO NOTHING');
});
router.post('/webhooks/provided', async (request) => {
  await db.rawQuery('INSERT INTO events (event_id) VALUES (?) ON CONFLICT (event_id) DO NOTHING', [request.eventId]);
});
router.post('/webhooks/generated-quoted', async () => {
  await db.rawQuery(\`INSERT INTO billing.events (label, "event_id") VALUES ('a,b', pg_catalog.gen_random_uuid()) ON CONFLICT ("event_id") DO NOTHING\`);
});
router.post('/webhooks/generated-other-field', async (request) => {
  await db.rawQuery('INSERT INTO events (row_id, event_id) VALUES (gen_random_uuid(), ?) ON CONFLICT (event_id) DO NOTHING', [request.eventId]);
});
router.post('/webhooks/generated-non-target-eventid', async (request) => {
  await db.rawQuery('INSERT INTO events (eventid, event_id) VALUES (gen_random_uuid(), ?) ON CONFLICT (event_id) DO NOTHING', [request.eventId]);
});`;
  assert.deepEqual(webhookLines('start/routes.ts', { 'start/routes.ts': source }), [4, 10]);
});

test('mutated local Nest path arrays and reassigned let route handlers are skipped', () => {
  const nestSource = `import { Controller, Post } from '@nestjs/common';
import { Payment } from './models';
const paths = ['webhooks'];
paths[0] = 'orders';
@Controller(paths)
class ReassignedOrders {
  @Post('stripe')
  async receive() { await Payment.create({}); }
}
const stable = ['webhooks'];
@Controller(stable)
class StableWebhook {
  @Post('stripe')
  async receive() { await Payment.create({}); }
}`;
  assert.deepEqual(webhookLines('controllers.ts', { 'controllers.ts': nestSource }), [14]);

  const mutableHandler = `import { Payment } from './models';
export let receive = async () => { await Payment.create({}); };
receive = async () => {};`;
  const reexportRoute = `export { receive as POST } from './mutable';`;
  assert.deepEqual(
    webhookLines('app/api/webhooks/stripe/route.ts', {
      'app/api/webhooks/stripe/route.ts': reexportRoute,
      'app/api/webhooks/stripe/mutable.ts': mutableHandler,
    }),
    [],
  );

  const mutatedNuxtOptions = `import { defineEventHandler } from 'h3';
import { Payment } from '../../../models';
const options = { handler: async () => { await Payment.create({}); } };
options.handler = async () => {};
export default defineEventHandler(options);`;
  const unchangedNuxtOptions = `import { defineEventHandler } from 'h3';
import { Payment } from '../../../models';
const options = { handler: async () => { await Payment.create({}); } };
export default defineEventHandler(options);`;
  assert.deepEqual(
    webhookLines('server/api/webhooks/stripe.post.ts', { 'server/api/webhooks/stripe.post.ts': mutatedNuxtOptions }),
    [],
  );
  assert.deepEqual(
    webhookLines('server/api/webhooks/stripe.post.ts', {
      'server/api/webhooks/stripe.post.ts': unchangedNuxtOptions,
    }),
    [3],
  );
});

test('Express array mounts, array routes, callback arrays, chained .route(), and strict middleware guards', () => {
  const files = {
    'node_modules/express/index.d.ts': `interface RouteChain {
      post(...handlers: unknown[]): RouteChain;
    }
    declare class RouterInstance {
      post(path: string | string[], ...handlers: unknown[]): void;
      use(path: string | string[], ...handlers: unknown[]): void;
      route(path: string | string[]): RouteChain;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'node_modules/drizzle-orm/index.d.ts': `export class PgTable { readonly eventId = {}; }
    export declare class PgDatabase {
      insert(table: unknown): {
        values(v: unknown): {
          onConflictDoNothing(opts: unknown): { returning(): Promise<unknown[]> };
        };
      };
    }`,
    'db.ts': `import { PgDatabase, PgTable } from 'drizzle-orm';
    export const events = new PgTable();
    export declare const db: PgDatabase;`,
    'main.ts': `import express, { Router } from 'express';
    import { Payment } from './models';
    import { db, events } from './db';
    const app = express();
    const rArrayMount = Router(), rArrayRoute = Router(), rChained = Router();
    const rConditional = Router(), rUnrelated = Router(), rInsertBefore = Router();
    rArrayMount.post('/stripe', async () => { await Payment.create({}); });
    rArrayRoute.post(['/webhooks', '/events'], async () => { await Payment.create({}); });
    rChained.route('/stripe').post(async () => { await Payment.create({}); });
    app.post('/webhooks', [async () => { await Payment.create({}); }]);
    async function conditionalClaim(req: { id?: string }) {
      if (req.id) {
        const claimed = await db.insert(events).values({ eventId: req.id }).onConflictDoNothing({ target: events.eventId }).returning();
        if (!claimed.length) return;
      }
    }
    async function unrelatedClaim(_req: { id: string }) {
      const claimed = await db.insert(events).values({ eventId: 'constant' }).onConflictDoNothing({ target: events.eventId }).returning();
      if (!claimed.length) return;
    }
    async function insertBeforeClaim(req: { id: string }) {
      await Payment.create({});
      const claimed = await db.insert(events).values({ eventId: req.id }).onConflictDoNothing({ target: events.eventId }).returning();
      if (!claimed.length) return;
    }
    rConditional.post('/stripe', conditionalClaim, async () => { await Payment.create({}); });
    rUnrelated.post('/stripe', unrelatedClaim, async () => { await Payment.create({}); });
    rInsertBefore.post('/stripe', insertBeforeClaim, async () => { await Payment.create({}); });
    app.use(['/webhooks', '/events'], rArrayMount);
    app.use('/webhooks', rArrayRoute);
    app.use('/webhooks', rChained);
    app.use('/webhooks', rConditional);
    app.use('/webhooks', rUnrelated);
    app.use('/webhooks', rInsertBefore);`,
  };
  // Line 30 is the `/events` path of the array route: mounted under `/webhooks` it is a webhook too.
  // The route at line 32 stays quiet: its claim callback cannot receive `next`, so the insert it
  // packs after itself never runs.
  assert.deepEqual(webhookLines('main.ts', files), [8, 10, 29, 30, 31, 33, 34]);
});

test('Nest RouterModule handles sibling precedence and conservative unresolved modules; Adonis handles aliased groups', () => {
  const files = {
    'billing.ts': `import { Controller, Module, Post } from '@nestjs/common';
    import { Payment } from './models';
    @Controller('stripe')
    export class BillingController {
      @Post()
      async receive() { await Payment.create({}); }
    }
    @Module({ controllers: [BillingController] })
    export class BillingModule {}`,
    'sibling-order.ts': `import { Module } from '@nestjs/common';
    import { RouterModule } from '@nestjs/core';
    import { BillingModule } from './billing';
    @Module({ imports: [BillingModule] })
    class ParentModule {}
    @Module({
      imports: [
        ParentModule,
        BillingModule,
        RouterModule.register([
          { path: 'webhooks', module: ParentModule, children: [{ path: 'child', module: BillingModule }] },
          { path: 'orders', module: BillingModule },
        ]),
      ],
    })
    class AppModule {}`,
    'unresolved-module.ts': `import { Module } from '@nestjs/common';
    import { RouterModule } from '@nestjs/core';
    import { BillingModule } from './billing';
    declare function dynamicModule(): typeof BillingModule;
    @Module({
      imports: [
        BillingModule,
        RouterModule.register([
          { path: 'webhooks', module: BillingModule },
          { path: 'orders', module: dynamicModule() },
        ]),
      ],
    })
    class AppModule {}`,
    'adonis-alias.ts': `import router from '@adonisjs/core/services/router';
    import { Payment } from './models';
    const apiRouter = router;
    apiRouter.group(() => {
      router.post('/stripe', async () => { await Payment.create({}); });
    }).prefix('/webhooks');`,
  };
  assert.deepEqual(webhookLines('sibling-order.ts', files), []);
  assert.deepEqual(webhookLines('unresolved-module.ts', files), []);
  assert.deepEqual(webhookLines('adonis-alias.ts', files), [5]);
});

test('webhook guards reject non-request conflict values, return next(), mutated Nest imports, mutable Adonis aliases, and Express error middleware', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'node_modules/drizzle-orm/index.d.ts': `export class PgTable { readonly eventId = {}; }
    export declare class PgDatabase {
      insert(table: unknown): {
        values(v: unknown): {
          onConflictDoNothing(opts: unknown): { returning(cols?: unknown): Promise<unknown[]> };
        };
      };
    }`,
    'db.ts': `import { PgDatabase, PgTable } from 'drizzle-orm';
    export const webhookEvents = new PgTable();
    export declare const db: PgDatabase;`,
    'drizzle-guards.ts': `import express from 'express';
    import { randomUUID } from 'crypto';
    import { db, webhookEvents } from './db';
    import { Payment } from './models';
    const app = express();
    app.post('/webhooks/random-id', async (req: { body: { accountId: string; eventId: string } }, res: { sendStatus(code: number): void }, next: () => void) => {
      const claimed = await db.insert(webhookEvents).values({ eventId: randomUUID(), accountId: req.body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
      if (!claimed.length) return res.sendStatus(200);
      next();
    }, async () => {
      await Payment.create({});
    });
    app.post('/webhooks/return-next', async (req: { body: { eventId: string } }, res: { sendStatus(code: number): void }, next: () => void) => {
      const claimed = await db.insert(webhookEvents).values({ eventId: req.body.eventId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
      if (!claimed.length) return next();
      res.sendStatus(200);
    }, async () => {
      await Payment.create({});
    });`,
    'billing.ts': `import { Controller, Module, Post } from '@nestjs/common';
    import { Payment } from './models';
    @Controller('stripe')
    export class BillingController {
      @Post()
      async receive() { await Payment.create({}); }
    }
    @Module({ controllers: [BillingController] })
    export class BillingModule {}`,
    'mutated-imports.ts': `import { Module } from '@nestjs/common';
    import { RouterModule } from '@nestjs/core';
    import { BillingModule } from './billing';
    const imports = [BillingModule];
    imports.length = 0;
    @Module({ imports })
    class WrapperModule {}
    @Module({ imports: [WrapperModule, RouterModule.register([{ path: 'webhooks', module: BillingModule }])] })
    class AppModule {}`,
    'adonis-mutable.ts': `import router from '@adonisjs/core/services/router';
    import { Payment } from './models';
    const otherRouter = router;
    let current = router;
    const grouped = current;
    current = otherRouter;
    grouped.group(() => {
      current.post('/stripe', async () => { await Payment.create({}); });
    }).prefix('/webhooks');`,
    'express-error-mw.ts': `import express, { Router } from 'express';
    import { Payment } from './models';
    const app = express();
    const router = Router();
    function auditError(err: unknown, req: unknown, res: unknown, next: () => void) {
      return Payment.create({});
    }
    router.post('/stripe', auditError, async (req, res) => {
      res.sendStatus(204);
    });
    router.post('/default-param', (req: unknown, res: unknown, next: () => void, extra = 1) => {
      return Payment.create({});
    }, async (req, res) => {
      res.sendStatus(204);
    });
    router.post('/rest-param', (req: unknown, res: unknown, next: () => void, ...rest: unknown[]) => {
      return Payment.create({});
    }, async (req, res) => {
      res.sendStatus(204);
    });
    app.use('/webhooks', router);`,
  };
  // Line 7 is the generated-key claim in earlier middleware; that insert cannot dedupe a redelivery.
  assert.deepEqual(webhookLines('drizzle-guards.ts', files), [7, 18]);
  assert.deepEqual(webhookLines('mutated-imports.ts', files), []);
  assert.deepEqual(webhookLines('adonis-mutable.ts', files), []);
  const errorMiddleware = webhookFindings('express-error-mw.ts', files);
  assert.deepEqual(
    errorMiddleware.map((finding) => finding.line),
    [21, 21],
  );
  // Both findings sit on the shared mount, so their routes tell them apart.
  assert.deepEqual(webhookRoutes(errorMiddleware), ['/webhooks/default-param', '/webhooks/rest-param']);
});

test('webhook guards follow event-ID aliases, skip empty-path Nest child prefixes, and exclude >3-param Express callbacks', () => {
  const files = {
    'node_modules/@nestjs/core/index.d.ts':
      'export declare class RouterModule { static register(routes: unknown[]): unknown; }',
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'node_modules/drizzle-orm/index.d.ts': `export class PgTable { readonly eventId = {}; }
    export declare class PgDatabase {
      insert(table: unknown): {
        values(v: unknown): {
          onConflictDoNothing(opts: unknown): { returning(cols?: unknown): Promise<unknown[]> };
        };
      };
    }`,
    'db.ts': `import { PgDatabase, PgTable } from 'drizzle-orm';
    export const webhookEvents = new PgTable();
    export declare const db: PgDatabase;`,
    'drizzle-alias.ts': `import express from 'express';
    import { randomUUID } from 'crypto';
    import { db, webhookEvents } from './db';
    import { Payment } from './models';
    const app = express();
    app.post('/webhooks/aliased-id', async (req: { body: { accountId: string; eventId: string } }, res: { sendStatus(code: number): void }, next: () => void) => {
      const eventId = req.body.eventId;
      const claimed = await db.insert(webhookEvents).values({ eventId, accountId: req.body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
      if (!claimed.length) return res.sendStatus(200);
      next();
    }, async () => {
      await Payment.create({});
    });
    app.post('/webhooks/aliased-generated-id', async (req: { body: { accountId: string } }, res: { sendStatus(code: number): void }, next: () => void) => {
      const eventId = randomUUID();
      const claimed = await db.insert(webhookEvents).values({ eventId, accountId: req.body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
      if (!claimed.length) return res.sendStatus(200);
      next();
    }, async () => {
      await Payment.create({});
    });`,
    'billing.ts': `import { Controller, Module, Post } from '@nestjs/common';
    import { Payment } from './models';
    @Controller('stripe')
    export class BillingController {
      @Post()
      async receive() { await Payment.create({}); }
    }
    @Module({ controllers: [BillingController] })
    export class BillingModule {}`,
    'nest-empty-child.ts': `import { Module } from '@nestjs/common';
    import { RouterModule } from '@nestjs/core';
    import { BillingModule } from './billing';
    @Module({
      imports: [
        BillingModule,
        RouterModule.register([
          { path: 'webhooks', children: [{ path: '', children: [{ path: 'orders', module: BillingModule }] }] },
        ]),
      ],
    })
    class AppModule {}`,
    'billing-root.ts': `import { Controller, Module, Post } from '@nestjs/common';
    import { Payment } from './models';
    @Controller('stripe')
    export class BillingRootController {
      @Post()
      async receive() { await Payment.create({}); }
    }
    @Module({ controllers: [BillingRootController] })
    export class BillingRootModule {}`,
    'nest-empty-root.ts': `import { Module } from '@nestjs/common';
    import { RouterModule } from '@nestjs/core';
    import { BillingRootModule } from './billing-root';
    @Module({
      imports: [
        BillingRootModule,
        RouterModule.register([
          { path: '', children: [{ path: 'webhooks', module: BillingRootModule }] },
        ]),
      ],
    })
    class AppModule {}`,
    'express-five-param.ts': `import express, { Router } from 'express';
    import { Payment } from './models';
    const app = express();
    const router = Router();
    function fiveParam(a: unknown, b: unknown, c: unknown, d: unknown, e: unknown) {
      return Payment.create({});
    }
    router.post('/stripe', fiveParam, async (req, res) => {
      res.sendStatus(204);
    });
    app.use('/webhooks', router);`,
  };
  // Line 16 is the aliased generated-key claim; its insert is reported instead of the later write.
  assert.deepEqual(webhookLines('drizzle-alias.ts', files), [16]);
  assert.deepEqual(webhookLines('nest-empty-child.ts', files), []);
  assert.deepEqual(webhookLines('nest-empty-root.ts', files), [7]);
  assert.deepEqual(webhookLines('express-five-param.ts', files), []);
});

test('Nest RouterModule expands statically resolvable spread controller arrays', () => {
  const files = {
    'node_modules/@nestjs/core/index.d.ts': `export declare class RouterModule { static register(routes: unknown[]): unknown; }`,
    'billing-spread.ts': `import { Controller, Module, Post } from '@nestjs/common';
    import { Payment } from './models';
    @Controller('stripe')
    export class SpreadBillingController {
      @Post()
      async receive() { await Payment.create({}); }
    }
    const extraControllers = [SpreadBillingController];
    @Module({ controllers: [...extraControllers] })
    export class SpreadBillingModule {}`,
    'nest-spread.ts': `import { Module } from '@nestjs/common';
    import { RouterModule } from '@nestjs/core';
    import { SpreadBillingModule } from './billing-spread';
    @Module({
      imports: [
        SpreadBillingModule,
        RouterModule.register([{ path: 'webhooks', module: SpreadBillingModule }]),
      ],
    })
    class AppModule {}`,
  };
  assert.deepEqual(webhookLines('nest-spread.ts', files), [7]);
});

test('a claim key must derive from the request, not from a generated or helper value', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'node_modules/drizzle-orm/index.d.ts': `export class PgTable { readonly eventId = {}; }
    export declare class PgDatabase {
      insert(table: unknown): {
        values(v: unknown): {
          onConflictDoNothing(opts: unknown): { returning(cols?: unknown): Promise<unknown[]> };
        };
      };
    }`,
    'db.ts': `import { PgDatabase, PgTable } from 'drizzle-orm';
    export const webhookEvents = new PgTable();
    export declare const db: PgDatabase;`,
    'main.ts': `import express from 'express';
    import { randomUUID } from 'crypto';
    import { db, webhookEvents } from './db';
    import { Payment } from './models';
    declare function makeEvent(req: unknown): { eventId: string };
    const app = express();
    app.post('/webhooks/generated-only', async (req: { body: { accountId: string } }) => {
      await db.insert(webhookEvents).values({ eventId: randomUUID(), accountId: req.body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId });
    });
    app.post('/webhooks/stable-only', async (req: { body: { accountId: string; eventId: string } }) => {
      await db.insert(webhookEvents).values({ eventId: req.body.eventId, accountId: req.body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId });
    });
    app.post('/webhooks/helper-key', async (req: { body: { accountId: string } }, res: { sendStatus(code: number): void }) => {
      const claimed = await db.insert(webhookEvents).values({ eventId: makeEvent(req).eventId, accountId: req.body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
      if (!claimed.length) return res.sendStatus(200);
      await Payment.create({});
    });
    app.post('/webhooks/parsed-body', async (req: { json(): Promise<{ id: string }> }, res: { sendStatus(code: number): void }) => {
      const event = await req.json();
      const claimed = await db.insert(webhookEvents).values({ eventId: event.id }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
      if (!claimed.length) return res.sendStatus(200);
      await Payment.create({});
    });`,
  };
  // A generated or helper-built key cannot dedupe a redelivery; the request reads still guard.
  assert.deepEqual(webhookLines('main.ts', files), [8, 14]);
});

test('a project Headers decorator that Nest does not supply cannot stand in for the delivery id', () => {
  const files = {
    'node_modules/drizzle-orm/index.d.ts': `export class PgTable { readonly eventId = {}; }
    export declare class PgDatabase {
      insert(table: unknown): {
        values(v: unknown): {
          onConflictDoNothing(opts: unknown): { returning(cols?: unknown): Promise<unknown[]> };
        };
      };
    }`,
    'db.ts': `import { PgDatabase, PgTable } from 'drizzle-orm';
    export const webhookEvents = new PgTable();
    export declare const db: PgDatabase;`,
    'custom-header.controller.ts': `import { Body, Controller, Post } from '@nestjs/common';
    import { db, webhookEvents } from './db';
    import { Payment } from './models';
    declare function Headers(name: string): ParameterDecorator;
    @Controller('webhooks')
    export class CustomHeaderController {
      @Post('delivery')
      async delivery(@Headers('x-github-delivery') deliveryId: string, @Body() body: { accountId: string }) {
        const claimed = await db.insert(webhookEvents).values({ eventId: deliveryId, accountId: body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
        if (!claimed.length) return;
        await Payment.create({ eventId: deliveryId });
      }
    }`,
  };
  assert.deepEqual(webhookLines('custom-header.controller.ts', files), [9]);
});

test('a direct Express webhook reports an insert in earlier middleware while a quiet chain stays quiet', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'main.ts': `import express from 'express';
    import { Payment } from './models';
    const app = express();
    app.post('/webhooks/audited', async (req: { body: { id: string } }, res: { sendStatus(code: number): void }, next: () => void) => {
      await Payment.create({ eventId: req.body.id });
      next();
    }, async (_req: unknown, res: { sendStatus(code: number): void }) => {
      res.sendStatus(204);
    });
    app.post('/webhooks/quiet-middleware', async (_req: unknown, _res: unknown, next: () => void) => {
      next();
    }, async () => {});`,
  };
  assert.deepEqual(webhookLines('main.ts', files), [5]);
});

test('a mixed Express route array still reports the path that only becomes a webhook under its mount', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string | string[], ...handlers: unknown[]): void;
      use(path: string | string[], ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'main.ts': `import express, { Router } from 'express';
    import { Payment } from './models';
    const app = express();
    const router = Router();
    router.post(['/webhooks', '/events'], async () => { await Payment.create({}); });
    app.use('/api/webhooks', router);`,
  };
  const findings = webhookFindings('main.ts', files);
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [5, 6],
  );
  assert.deepEqual(webhookRoutes(findings), ['/webhooks', '/api/webhooks/events']);
});

test('Nest RouterModule loads modules supplied through a static spread imports array', () => {
  const files = {
    'node_modules/@nestjs/core/index.d.ts':
      'export declare class RouterModule { static register(routes: unknown[]): unknown; }',
    'spread-loaded.ts': `import { Controller, Module, Post } from '@nestjs/common';
    import { Payment } from './models';
    @Controller('stripe')
    export class SpreadLoadedController {
      @Post()
      async receive() { await Payment.create({}); }
    }
    @Module({ controllers: [SpreadLoadedController] })
    export class SpreadLoadedModule {}`,
  };
  const root = (spread: string) => `import { Module } from '@nestjs/common';
    import { RouterModule } from '@nestjs/core';
    import { SpreadLoadedModule } from './spread-loaded';
    ${spread}
    @Module({
      imports: [...featureModules, RouterModule.register([{ path: 'webhooks', module: SpreadLoadedModule }])],
    })
    class Root {}`;
  const findings = webhookFindings('main.ts', {
    ...files,
    'main.ts': root('const featureModules = [SpreadLoadedModule];'),
  });
  assert.equal(findings.length, 1);
  assert.deepEqual(webhookRoutes(findings), ['/webhooks/stripe']);
  const unresolved = { ...files, 'main.ts': root('declare const featureModules: unknown[];') };
  assert.deepEqual(webhookLines('main.ts', unresolved), []);
});

test('a JSON-parsed request body event id is a stable Drizzle claim key', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'node_modules/drizzle-orm/index.d.ts': `export class PgTable { readonly eventId = {}; }
    export declare class PgDatabase {
      insert(table: unknown): {
        values(v: unknown): {
          onConflictDoNothing(opts: unknown): { returning(cols?: unknown): Promise<unknown[]> };
        };
      };
    }`,
    'db.ts': `import { PgDatabase, PgTable } from 'drizzle-orm';
    export const webhookEvents = new PgTable();
    export declare const db: PgDatabase;`,
    'main.ts': `import express from 'express';
import { db, webhookEvents } from './db';
import { Payment } from './models';
const app = express();
app.post('/webhooks/parsed', async (req: { body: string }, res: { sendStatus(code: number): void }) => {
  const event = JSON.parse(req.body);
  const claimed = await db.insert(webhookEvents).values({ eventId: event.id }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
  if (!claimed.length) return res.sendStatus(200);
  await Payment.create({});
  res.sendStatus(200);
});
app.post('/webhooks/shadowed-json', async (req: { body: string }, res: { sendStatus(code: number): void }) => {
  const JSON = { parse: (value: string) => ({ id: value }) };
  const event = JSON.parse(req.body);
  const claimed = await db.insert(webhookEvents).values({ eventId: event.id }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
  if (!claimed.length) return res.sendStatus(200);
  await Payment.create({});
  res.sendStatus(200);
});`,
  };
  // The built-in `JSON.parse` keeps the delivery's event id; a project look-alike does not.
  assert.deepEqual(webhookLines('main.ts', files), [15]);
});

test('an Express callback that cannot receive next hides the callbacks after it', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'main.ts': `import express from 'express';
import { Payment } from './models';
const app = express();
app.post('/webhooks/unreachable',
  (_req: unknown, res: { sendStatus(code: number): void }) => res.sendStatus(204),
  async () => { await Payment.create({}); },
  async () => {},
);
app.post('/webhooks/reachable',
  async () => { await Payment.create({}); },
  (_req: unknown, res: { sendStatus(code: number): void }) => res.sendStatus(204),
);`,
  };
  // Only the callbacks that run before the chain ends are on the delivery path.
  assert.deepEqual(webhookLines('main.ts', files), [10]);
});

test('a generated claim key without a request parameter stays reported', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'node_modules/drizzle-orm/index.d.ts': `export class PgTable { readonly eventId = {}; }
    export declare class PgDatabase {
      insert(table: unknown): {
        values(v: unknown): {
          onConflictDoNothing(opts: unknown): { returning(cols?: unknown): Promise<unknown[]> };
        };
      };
    }`,
    'db.ts': `import { PgDatabase, PgTable } from 'drizzle-orm';
    export const webhookEvents = new PgTable();
    export declare const db: PgDatabase;`,
    'main.ts': `import express from 'express';
import { randomUUID } from 'crypto';
import { db, webhookEvents } from './db';
import { Payment } from './models';
const app = express();
app.post('/webhooks/generated', async ({ body }: { body: { accountId: string } }) => {
  const claimed = await db.insert(webhookEvents).values({ eventId: randomUUID(), accountId: body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
  if (!claimed.length) return;
  await Payment.create({});
});
app.post('/webhooks/destructured-body', async ({ body }: { body: { accountId: string; eventId: string } }) => {
  const claimed = await db.insert(webhookEvents).values({ eventId: body.eventId, accountId: body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
  if (!claimed.length) return;
  await Payment.create({});
});`,
  };
  // A generated value cannot dedupe a redelivery, but an event-id-shaped destructured body field can.
  assert.deepEqual(webhookLines('main.ts', files), [7]);
});

test('a Nest @Header method decorator on a parameter is not an inbound event id', () => {
  const files = {
    'node_modules/@nestjs/common/index.d.ts': `
      export declare function Module(metadata: object): ClassDecorator;
      export declare function Controller(path?: string | string[] | { path?: string | string[] }): ClassDecorator;
      export declare function Post(path?: string | string[]): MethodDecorator;
      export declare function Headers(name?: string): ParameterDecorator;
      export declare function Header(name: string, value?: string): MethodDecorator;
      export declare function Body(): ParameterDecorator;`,
    'node_modules/drizzle-orm/index.d.ts': `export class PgTable { readonly eventId = {}; }
    export declare class PgDatabase {
      insert(table: unknown): {
        values(v: unknown): {
          onConflictDoNothing(opts: unknown): { returning(cols?: unknown): Promise<unknown[]> };
        };
      };
    }`,
    'db.ts': `import { PgDatabase, PgTable } from 'drizzle-orm';
    export const webhookEvents = new PgTable();
    export declare const db: PgDatabase;`,
    'webhook.controller.ts': `import { Controller, Header, Post } from '@nestjs/common';
import { db, webhookEvents } from './db';
import { Payment } from './models';
@Controller('webhooks')
export class WebhooksController {
  @Post('stripe')
  async stripe(@Header('x-github-delivery') deliveryId: string) {
    const claimed = await db.insert(webhookEvents).values({ eventId: deliveryId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
    if (!claimed.length) return;
    await Payment.create({});
  }
}`,
  };
  // `@Header` sets a response header; only `@Headers` injects an inbound value.
  assert.deepEqual(webhookLines('webhook.controller.ts', files), [8]);
});

test('a module imported through a dynamic-module call contributes its controllers', () => {
  const files = {
    'node_modules/@nestjs/core/index.d.ts':
      'export declare class RouterModule { static register(routes: unknown[]): unknown; }',
    'billing.module.ts': `import { Controller, Module, Post } from '@nestjs/common';
import { Payment } from './models';
@Controller('billing')
class Billing {
  @Post('stripe')
  async receive() { await Payment.create({}); }
}
@Module({ controllers: [Billing] })
export class BillingModule {
  static forRoot() { return { module: BillingModule }; }
}`,
    'main.ts': `import { Module } from '@nestjs/common';
import { RouterModule } from '@nestjs/core';
import { BillingModule } from './billing.module';
@Module({ imports: [BillingModule.forRoot(), RouterModule.register([{ path: 'webhooks', module: BillingModule }])] })
class Root {}`,
  };
  assert.deepEqual(webhookLines('main.ts', files), [4]);
});

test('a chained Express route with a webhook path is reported directly', () => {
  const files = {
    'node_modules/express/index.d.ts': `interface RouteChain {
      post(...handlers: unknown[]): RouteChain;
    }
    declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
      route(path: string): RouteChain;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'main.ts': `import express, { Router } from 'express';
import { Payment } from './models';
const app = express();
const router = Router();
router.route('/webhooks').post(async () => { await Payment.create({}); });
router.route('/stripe').post(async () => { await Payment.create({}); });
app.use('/api', router);
app.use('/webhooks', router);`,
  };
  // The chained webhook path is reported at its own registration, and the chained non-webhook path
  // only becomes a webhook under the mount.
  assert.deepEqual(webhookLines('main.ts', files), [5, 8]);
});

test('passing next to a helper without calling it does not advance the middleware chain', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'node_modules/drizzle-orm/index.d.ts': `export class PgTable { readonly eventId = {}; }
    export declare class PgDatabase {
      insert(table: unknown): {
        values(v: unknown): {
          onConflictDoNothing(opts: unknown): { returning(cols?: unknown): Promise<unknown[]> };
        };
      };
    }`,
    'db.ts': `import { PgDatabase, PgTable } from 'drizzle-orm';
    export const webhookEvents = new PgTable();
    export declare const db: PgDatabase;`,
    'main.ts': `import express from 'express';
import { db, webhookEvents } from './db';
import { Payment } from './models';
const app = express();
function forward(next: () => void) { void next; }
app.post('/webhooks/pass-next', async (req: { body: { accountId: string; eventId: string } }, res: { sendStatus(code: number): void }, next: () => void) => {
  forward(next);
  const claimed = await db.insert(webhookEvents).values({ eventId: req.body.eventId, accountId: req.body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
  if (!claimed.length) return res.sendStatus(200);
  return;
}, async () => { await Payment.create({}); });`,
  };
  // The claim is after the helper call, which does not advance the chain, so the delivery is guarded.
  assert.deepEqual(webhookLines('main.ts', files), []);
});

test('a request method that generates its result is not a stable claim key', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'node_modules/drizzle-orm/index.d.ts': `export class PgTable { readonly eventId = {}; }
    export declare class PgDatabase {
      insert(table: unknown): {
        values(v: unknown): {
          onConflictDoNothing(opts: unknown): { returning(cols?: unknown): Promise<unknown[]> };
        };
      };
    }`,
    'db.ts': `import { PgDatabase, PgTable } from 'drizzle-orm';
    export const webhookEvents = new PgTable();
    export declare const db: PgDatabase;`,
    'main.ts': `import express from 'express';
import { db, webhookEvents } from './db';
import { Payment } from './models';
const app = express();
app.post('/webhooks/method-key', async (req: { makeEvent(): { eventId: string }; body: { accountId: string } }, res: { sendStatus(code: number): void }) => {
  const claimed = await db.insert(webhookEvents).values({ eventId: req.makeEvent().eventId, accountId: req.body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
  if (!claimed.length) return res.sendStatus(200);
  await Payment.create({});
});`,
  };
  // `makeEvent` is not a request data accessor, so its event ID is generated per delivery.
  assert.deepEqual(webhookLines('main.ts', files), [6]);
});

test('a generated object cannot stand in for a delivery event ID without a request parameter', () => {
  const files = {
    'node_modules/express/index.d.ts': `declare class RouterInstance {
      post(path: string, ...handlers: unknown[]): void;
      use(path: string, ...handlers: unknown[]): void;
    }
    export function Router(): RouterInstance;
    export default function express(): RouterInstance;`,
    'node_modules/drizzle-orm/index.d.ts': `export class PgTable { readonly eventId = {}; }
    export declare class PgDatabase {
      insert(table: unknown): {
        values(v: unknown): {
          onConflictDoNothing(opts: unknown): { returning(cols?: unknown): Promise<unknown[]> };
        };
      };
    }`,
    'db.ts': `import { PgDatabase, PgTable } from 'drizzle-orm';
    export const webhookEvents = new PgTable();
    export declare const db: PgDatabase;`,
    'main.ts': `import express from 'express';
import { randomUUID } from 'crypto';
import { db, webhookEvents } from './db';
import { Payment } from './models';
const app = express();
app.post('/webhooks/generated-object', async ({ body }: { body: { accountId: string } }) => {
  const event = { id: randomUUID() };
  const claimed = await db.insert(webhookEvents).values({ eventId: event.id, accountId: body.accountId }).onConflictDoNothing({ target: webhookEvents.eventId }).returning({ id: webhookEvents.eventId });
  if (!claimed.length) return;
  await Payment.create({});
});`,
  };
  // The handler's own object is generated per delivery, so its `id` cannot dedupe a redelivery.
  assert.deepEqual(webhookLines('main.ts', files), [8]);
});

test('a dynamic-module call loads the module it returns, not the class the static method belongs to', () => {
  const files = {
    'node_modules/@nestjs/core/index.d.ts':
      'export declare class RouterModule { static register(routes: unknown[]): unknown; }',
    'billing.module.ts': `import { Controller, Module, Post } from '@nestjs/common';
import { Payment } from './models';
@Controller('billing')
class Billing {
  @Post('stripe')
  async receive() { await Payment.create({}); }
}
@Controller('empty')
class Empty {
  @Post('stripe')
  async receive() { await Payment.create({}); }
}
@Module({ controllers: [Billing] })
export class BillingModule {
  static forRoot() { return { module: EmptyModule }; }
}
@Module({ controllers: [Empty] })
export class EmptyModule {}`,
    'main.ts': `import { Module } from '@nestjs/common';
import { RouterModule } from '@nestjs/core';
import { BillingModule } from './billing.module';
@Module({ imports: [BillingModule.forRoot(), RouterModule.register([{ path: 'webhooks', module: BillingModule }])] })
class Root {}`,
  };
  // Nest loads `EmptyModule`, so BillingModule's controller never runs under `/webhooks`.
  assert.deepEqual(webhookLines('main.ts', files), []);
});

test('a dynamic-module call with an unresolved return supplies no loaded module', () => {
  const files = {
    'node_modules/@nestjs/core/index.d.ts':
      'export declare class RouterModule { static register(routes: unknown[]): unknown; }',
    'billing.module.ts': `import { Controller, Module, Post } from '@nestjs/common';
import { Payment } from './models';
@Controller('billing')
class Billing {
  @Post('stripe')
  async receive() { await Payment.create({}); }
}
@Module({ controllers: [Billing] })
export class BillingModule {
  static forRoot() { return buildModule(); }
}`,
    'main.ts': `import { Module } from '@nestjs/common';
import { RouterModule } from '@nestjs/core';
import { BillingModule } from './billing.module';
@Module({ imports: [BillingModule.forRoot(), RouterModule.register([{ path: 'webhooks', module: BillingModule }])] })
class Root {}`,
  };
  // The receiver is not evidence: an unresolved dynamic module is never assumed loaded.
  assert.deepEqual(webhookLines('main.ts', files), []);
});

test('a dynamic-module result adds its controllers to the loaded module', () => {
  const files = {
    'node_modules/@nestjs/core/index.d.ts':
      'export declare class RouterModule { static register(routes: unknown[]): unknown; }',
    'billing.module.ts': `import { Controller, Post } from '@nestjs/common';
import { Payment } from './models';
@Controller('stripe')
class DynamicBilling {
  @Post('receive')
  async receive() { await Payment.create({}); }
}
export class BillingModule {
  static forRoot() { return { module: BillingModule, controllers: [DynamicBilling] }; }
}`,
    'main.ts': `import { Module } from '@nestjs/common';
import { RouterModule } from '@nestjs/core';
import { BillingModule } from './billing.module';
@Module({ imports: [BillingModule.forRoot(), RouterModule.register([{ path: 'webhooks', module: BillingModule }])] })
class Root {}`,
  };
  assert.deepEqual(webhookLines('main.ts', files), [4]);
});
