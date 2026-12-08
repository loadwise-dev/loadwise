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
    export declare function Controller(path?: string | { path?: string }): ClassDecorator;
    export declare function Post(path?: string): MethodDecorator;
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
    exports: { './orm': { types: './orm.d.ts' } },
  }),
  'node_modules/@adonisjs/core/services/router.d.ts': `
    import type { Router } from '@adonisjs/http-server';
    declare let router: Router;
    export { router as default };`,
  'node_modules/@adonisjs/lucid/orm.d.ts': `
    export interface LucidModel {
      new (): object;
      create(values: object): Promise<unknown>;
      find(id: unknown): Promise<unknown>;
    }
    export declare const BaseModel: LucidModel;`,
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
