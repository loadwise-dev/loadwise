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
    export declare function Controller(path?: string | string[] | { path?: string | string[] }): ClassDecorator;
    export declare function Post(path?: string | string[]): MethodDecorator;
    export declare function Get(path?: string): MethodDecorator;`,
  'node_modules/@adonisjs/http-server/index.d.ts': `
    export declare class Router {
      post(pattern: string, handler: unknown): unknown;
      get(pattern: string, handler: unknown): unknown;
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

// Lines of webhook findings in `fileName`, analyzed with the other files of the project around it.
function webhookLines(fileName: string, files: FileMap): number[] {
  const project = { ...packages, ...files };
  const lines = (program: ProgramAdapter, file: Parameters<typeof analyzeFile>[1]) =>
    analyzeFile(program, file)
      .filter((finding) => finding.ruleId === webhookRule)
      .map((finding) => finding.line ?? 0);
  if (native) return native.withNativeFixture(fileName, project, lines);
  return withProgram('', project, (program) => lines(program, sourceFileEndingWith(program, fileName)));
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
