// Order endpoints on MikroORM. The positive only serializes the entities it loads; the negative
// changes and flushes them, so it needs the identity map.
import express from 'express';
import type { EntityManager } from '@mikro-orm/postgresql';
import { Order } from './order.entity.js';

export function ordersRouter(em: EntityManager) {
  const router = express.Router();

  router.get('/orders', async (_req, res) => {
    const orders = await em.find(Order, { status: 'open' }, { limit: 50, orderBy: { id: 'asc' } }); // expect: mikroorm-missing-identity-map-bypass
    res.json(orders);
  });

  router.post('/orders/close', async (_req, res) => {
    const orders = await em.find(Order, { status: 'open' }, { limit: 50 }); // clean: mikroorm-missing-identity-map-bypass
    for (const order of orders) order.status = 'closed';
    await em.flush();
    res.json(orders);
  });

  return router;
}
