import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';

const ruleId = 'mikroorm-missing-identity-map-bypass';
const mikroOrmTypes = {
  'node_modules/@mikro-orm/core/index.d.ts': `
    export declare class EntityManager {
      find<T>(entity: new () => T, where: object, options?: object): Promise<T[]>;
      findAll<T>(entity: new () => T, options?: object): Promise<T[]>;
      findAndCount<T>(entity: new () => T, where: object, options?: object): Promise<[T[], number]>;
      flush(): Promise<void>;
      persist(entity: object): EntityManager;
    }
    export declare class EntityRepository<T> {
      find(where: object, options?: object): Promise<T[]>;
    }
    export declare function wrap<T>(entity: T): { assign(data: object): T };
  `,
};

function warnings(source: string, files: Record<string, string> = mikroOrmTypes) {
  return lint(
    `import express from 'express';
import { EntityManager, EntityRepository, wrap } from '@mikro-orm/core';
class Order { id!: number; total!: number; label(): string { return String(this.id); } }
declare const em: EntityManager;
const app = express();
${source}`,
    files,
  )
    .filter((finding) => finding.ruleId === ruleId)
    .map(({ line }) => line);
}

test('EntityManager reads that are only returned or serialized are reported', () => {
  assert.deepEqual(
    warnings(`app.get('/orders', async (req, res) => {
  res.json(await em.find(Order, { total: 1 }));
});
app.get('/all', async (req, res) => {
  const orders = await em.findAll(Order, { limit: 20 });
  if (!orders.length) return res.json([]);
  res.json(orders.filter((order) => order.total > 0));
  res.json(orders);
});
app.get('/page', async (req, res) => em.findAndCount(Order, {}, { limit: 20, orderBy: { id: 'asc' } }));
export async function cacheOrders() {
  const orders = await em.find(Order, {});
  return JSON.stringify(orders);
}`),
    [7, 10, 15, 17],
  );
});

test('changed, persisted, populated, locked or bypassed reads stay quiet', () => {
  assert.deepEqual(
    warnings(`declare const options: object;
declare const repo: EntityRepository<Order>;
declare const other: any;
app.get('/a', async (req, res) => res.json(await em.find(Order, {}, { disableIdentityMap: true })));
app.get('/explicit-tracking', async (req, res) => res.json(await em.find(Order, {}, { disableIdentityMap: false })));
app.get('/b', async (req, res) => res.json(await em.find(Order, {}, { populate: ['lines'] })));
app.get('/c', async (req, res) => res.json(await em.find(Order, {}, options)));
app.get('/d', async (req, res) => res.json(await em.find(Order, {}, { ...options })));
app.get('/e', async (req, res) => res.json(await em.find(Order, {}, { lockMode: 4 })));
app.get('/f', async (req, res) => {
  const orders = await em.find(Order, {});
  orders[0].total = 2;
  res.json(orders);
});
app.get('/g', async (req, res) => {
  const orders = await em.find(Order, {});
  res.json(orders.map((order) => order.label()));
  res.json(orders);
});
app.get('/h', async (req, res) => {
  const orders = await em.find(Order, {});
  wrap(orders[0]).assign({ total: 3 });
  res.json(orders);
});
app.get('/j', async (req, res) => res.json(await repo.find({})));
app.get('/k', async (req, res) => res.json(await other.find(Order, {})));
app.get('/l', async (req, res) => {
  const orders = await em.find(Order, {});
  em.persist(orders[0]);
  res.json(orders);
});
export async function loadOrders() {
  return em.find(Order, {});
}`),
    [],
  );
});

test('persistence that does not name the read result does not hide a read-only result', () => {
  assert.deepEqual(
    warnings(`app.get('/flush-after', async (req, res) => {
  const orders = await em.findAll(Order);
  await em.flush();
  res.json(orders);
});
app.get('/flush-before-callback', async (req, res) => {
  await em.flush();
  setImmediate(async () => res.json(await em.find(Order, {})));
});
app.get('/other-persist', async (req, res) => {
  const orders = await em.find(Order, {});
  em.persist({ id: 1 });
  res.json(orders);
});`),
    [7, 13, 16],
  );
});

test('an EntityManager is recognised from a typed @mikro-orm import without installed types', () => {
  assert.deepEqual(
    warnings(
      `app.get('/orders', async (req, res) => {
  res.json(await em.find(Order, {}));
});`,
      {},
    ),
    [7],
  );
});

test('an Object.assign into a fresh literal does not hide a read-only result, while an entity target keeps tracking', () => {
  assert.deepEqual(
    warnings(`app.get('/unrelated', async (req, res) => {
  const metadata = Object.assign({}, { label: 'orders' });
  res.setHeader('X-Result', metadata.label);
  res.json(await em.find(Order, {}));
});
app.get('/mutated', async (req, res) => {
  const orders = await em.find(Order, {});
  Object.assign(orders[0], { total: 3 });
  res.json(orders);
});
app.get('/unknown', async (req, res) => {
  const orders = await em.find(Order, {});
  Object.assign({}, req.body);
  res.json(orders);
});`),
    [9, 17],
  );
});

test('a serialized rows binding does not hide writes through the original tuple', () => {
  assert.deepEqual(
    warnings(`app.get('/page', async (req, res) => {
  const page = await em.findAndCount(Order, {});
  const [orders] = page;
  page[0][0].total = 2;
  res.json(orders);
});
app.get('/indexed', async (req, res) => {
  const page = await em.findAndCount(Order, {});
  const orders = page[0];
  res.json(orders);
});`),
    [13],
  );
});

test('a stored findAndCount tuple is reported when serialized, while a mutated tuple keeps tracking', () => {
  assert.deepEqual(
    warnings(`app.get('/page', async (req, res) => {
  const page = await em.findAndCount(Order, {});
  page[0][0].total = 2;
  res.json(page);
});
app.get('/count', async (req, res) => {
  const page = await em.findAndCount(Order, {});
  res.json(page);
});
app.get('/returned', async (req, res) => {
  const page = await em.findAndCount(Order, {});
  return page;
});`),
    [12, 16],
  );
});

test('a MongoEntityManager is recognised from a typed @mikro-orm/mongodb import without installed types', () => {
  const findings = lint(
    `import express from 'express';
import type { MongoEntityManager } from '@mikro-orm/mongodb';
class Order { id!: number; }
declare const em: MongoEntityManager;
const app = express();
app.get('/orders', async (req, res) => {
  res.json(await em.find(Order, {}));
});`,
    {},
  );
  assert.deepEqual(
    findings.filter((finding) => finding.ruleId === ruleId).map(({ line }) => line),
    [7],
  );
});

test('a read in a callback is reported when its request handler only flushes unrelated work', () => {
  assert.deepEqual(
    warnings(`app.get('/orders', async (req, res) => {
  await em.flush();
  setImmediate(async () => res.json(await em.find(Order, {})));
});`),
    [8],
  );
});

test('an entity aliased or handed to a helper keeps the identity map', () => {
  assert.deepEqual(
    warnings(`declare function markPaid(order: Order): Promise<void>;
declare function saveAll(): Promise<void>;
app.get('/alias', async (req, res) => {
  const orders = await em.find(Order, {});
  const first = orders[0];
  first.total = 2;
  await saveAll();
  res.json(orders);
});
app.get('/helper', async (req, res) => {
  const orders = await em.find(Order, {});
  await markPaid(orders[0]);
  res.json(orders);
});`),
    [],
  );
});

test('a write through a nested member of a loaded entity keeps the identity map', () => {
  assert.deepEqual(
    warnings(`app.get('/orders', async (req, res) => {
  const orders = await em.find(Order, {});
  (orders[0] as any).shipping.city = 'X';
  orders[1].label;
  res.json(orders);
});`),
    [],
  );
});

test('reads that refresh managed entities stay quiet', () => {
  assert.deepEqual(
    warnings(`app.get('/refresh-read', async (req, res) => res.json(await em.find(Order, {}, { refresh: true })));
app.get('/refresh-all', async (req, res) => res.json(await em.findAll(Order, { refresh: true })));
app.get('/refresh-unknown', async (req, res) => res.json(await em.findAll(Order, { refresh: req.query.reload })));
app.get('/no-refresh', async (req, res) => res.json(await em.findAll(Order, { refresh: false })));
app.get('/plain-read', async (req, res) => res.json(await em.find(Order, {})));`),
    [9, 10],
  );
});

test('nested entity calls and callback writes keep tracking while field reads still report', () => {
  for (const use of [
    'orders[0].shipping.rename("X");',
    'orders.forEach((order) => { order.shipping.city = "X"; });',
    'orders.forEach((order) => { const shipping = order.shipping; shipping.city = "X"; });',
    'orders.map((order) => order.shipping.rename("X"));',
    "orders.forEach((_o, _i, rows) => { rows[0].status = 'done'; });",
    "orders.reduce((_t, order) => { order.status = 'done'; return 0; }, 0);",
  ]) {
    assert.deepEqual(
      warnings(`app.get('/changed', async (req, res) => {
  const orders = await em.find(Order, {});
  ${use}
  res.json(orders);
});`),
      [],
      use,
    );
  }
  assert.deepEqual(
    warnings(`app.get('/read-only', async (req, res) => {
  const orders = await em.find(Order, {});
  orders.map((order) => order.shipping.city);
  res.json(orders);
});
app.get('/read-only-alias', async (req, res) => {
  const orders = await em.find(Order, {});
  orders.map((order) => {
    const shipping = order.shipping;
    return shipping.city;
  });
  res.json(orders);
});`),
    [7, 12],
  );
});

test('chained responses, mapped results, destructured findAndCount, and unrelated persistence names still report', () => {
  assert.deepEqual(
    warnings(`declare const cache: { flush(): Promise<void> };
app.get('/chained', async (req, res) => {
  await cache.flush();
  res.status(200).json(await em.find(Order, {}));
});
app.get('/mapped', async (req, res) => {
  const orders = await em.find(Order, {});
  const dtos = orders.map((order) => ({ id: order.id }));
  res.json(dtos);
});
app.get('/destructured', async (req, res) => {
  const [orders] = await em.findAndCount(Order, {});
  res.status(200).json(orders);
});
app.get('/non-response-helper', async (req, res) => {
  const orders = await em.find(Order, {});
  res.locals.processor.send(orders);
});
app.get('/non-response-call', async (req, res) => {
  const orders = await em.find(Order, {});
  res.getService().send(orders);
});
app.get('/first-element', async (req, res) => {
  const orders = await em.find(Order, {});
  res.json(orders[0]);
});
app.get('/wrapped-direct', async (req, res) => {
  res.json({ orders: await em.find(Order, {}) });
});
app.get('/wrapped-var', async (req, res) => {
  const orders = await em.find(Order, {});
  res.json({ data: orders });
});
app.get('/inline-mapped', async (req, res) => {
  res.json((await em.find(Order, {})).map((order) => order.id));
});`),
    [9, 12, 17, 29, 33, 36, 40],
  );
});

test('callback helper calls on entity members stay quiet while index parameters in map still report', () => {
  assert.deepEqual(
    warnings(`declare function markPaid(target: unknown): Promise<void>;
app.get('/callback-member-arg', async (req, res) => {
  const orders = await em.find(Order, {});
  orders.forEach((_order, _index, rows) => {
    markPaid(rows[0]);
  });
  res.json(orders);
});
app.get('/callback-nested-arg', async (req, res) => {
  const orders = await em.find(Order, {});
  orders.forEach((order: any) => {
    markPaid(order.shipping);
  });
  res.json(orders);
});
app.get('/mapped-with-index', async (req, res) => {
  const orders = await em.find(Order, {});
  res.json(orders.map((order, index) => ({ id: order.id, index })));
});
app.get('/callback-literal-arg', async (req, res) => {
  const orders = await em.find(Order, {});
  orders.forEach((_order, _index, rows) => {
    markPaid({ order: rows[0] });
  });
  res.json(orders);
});
app.get('/callback-literal-mapped', async (req, res) => {
  const orders = await em.find(Order, {});
  res.json(orders.map((order) => ({ id: order.id })));
});`),
    [22, 33],
  );
});

test('a helper call on a member of a stored element keeps the identity map', () => {
  assert.deepEqual(
    warnings(`declare function markPaid(target: unknown): Promise<void>;
app.get('/stored-member-arg', async (req, res) => {
  const orders = await em.find(Order, {});
  const first = orders.find((order) => order.total > 0);
  if (!first) return res.json([]);
  markPaid(first.shipping);
  res.json(first);
});
app.get('/stored-member-serialized', async (req, res) => {
  const orders = await em.find(Order, {});
  const first = orders.find((order) => order.total > 0);
  if (first) res.json(first.shipping);
});
app.get('/stored-element-serialized', async (req, res) => {
  const orders = await em.find(Order, {});
  const first = orders.find((order) => order.total > 0);
  res.json(first);
});`),
    [15, 20],
  );
});

test('a Koa response body serializes the read, so it keeps the identity-map finding', () => {
  assert.deepEqual(
    warnings(`app.get('/koa', async (ctx: any) => {
  ctx.body = await em.find(Order, {});
});
app.get('/koa-chained', async (ctx: { status: number; body: unknown }) => {
  const orders = await em.findAll(Order);
  ctx.status = 200;
  ctx.body = orders;
});`),
    [7, 10],
  );
});

test('promise callbacks, returned containers, indexed results, remapped tuples and body writes are followed', () => {
  assert.deepEqual(
    warnings(`app.get('/then', async (req, res) => {
  em.find(Order, {}).then((rows) => res.json(rows));
});
app.get('/returned-literal', async (req, res) => {
  return { orders: await em.find(Order, {}) };
});
app.get('/returned-array', async (req, res) => {
  return [await em.find(Order, {})];
});
app.get('/indexed', async (req, res) => {
  res.json((await em.find(Order, {}))[0]);
});
app.get('/stored-tuple', async (req, res) => {
  const page = await em.findAndCount(Order, {});
  const [orders] = page;
  res.json(orders);
});
app.get('/body-plain', async (ctx: any) => {
  const orders = await em.find(Order, {});
  ctx.body = orders;
});`),
    [7, 10, 13, 16, 19, 24],
  );
});

test('a written or escaped use on the followed path keeps the identity map', () => {
  assert.deepEqual(
    warnings(`app.get('/then-mutated', async (req, res) => {
  em.find(Order, {}).then((rows) => {
    rows[0].total = 1;
    res.json(rows);
  });
});
app.get('/body-mutated', async (ctx: any) => {
  const orders = await em.find(Order, {});
  ctx.body = orders;
  ctx.body[0].total = 3;
});
app.get('/stored-tuple-mutated', async (req, res) => {
  const page = await em.findAndCount(Order, {});
  const [orders] = page;
  orders[0].total = 3;
  res.json(orders);
});`),
    [],
  );
});

test('a reducer without an initial value can mutate the first element through its accumulator', () => {
  assert.deepEqual(
    warnings(`app.get('/reduce-write', async (req, res) => {
  const orders = await em.find(Order, {});
  orders.reduce((acc, order) => { acc.total = order.total; return acc; });
  res.json(orders);
});
app.get('/reduce-initial', async (req, res) => {
  const orders = await em.find(Order, {});
  orders.reduce((acc, order) => acc, 0);
  res.json(orders);
});`),
    [12],
  );
});
