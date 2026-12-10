// Request numbers in Koa and Hono handlers. Positives use the parsed number as a slice bound or an
// index with no NaN check; negatives read server state or a validated value.
import Router from '@koa/router';
import { Hono } from 'hono';

const items: string[] = [];
const router = new Router();
const app = new Hono();

router.get('/items', async (ctx) => {
  ctx.body = items.slice(0, Number(ctx.query.limit)); // expect: request-number-unvalidated
});

router.get('/items/default', async (ctx) => {
  ctx.body = items.slice(0, Number(ctx.state.pageSize)); // clean: request-number-unvalidated
});

app.get('/items', (c) => c.json(items.slice(0, Number(c.req.query('limit'))))); // expect: request-number-unvalidated

app.get('/items/validated', (c: any) => c.json(items.slice(0, Number(c.req.valid('query').limit)))); // clean: request-number-unvalidated
