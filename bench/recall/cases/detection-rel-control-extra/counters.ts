import type { Redis } from 'ioredis';
import type { DataSource, Repository } from 'typeorm';

export async function countVisit(redis: Redis, key: string) {
  await redis.incr(key); // expect: redis-incr-then-expire
  await redis.expire(key, 60);
}

export async function countVisitAtomically(redis: Redis, key: string) {
  await redis.multi().incr(key).expire(key, 60).exec(); // clean: redis-incr-then-expire
}

declare const store: DataSource;
declare const visits: Repository<{ id: number }>;

export async function recordVisit(id: number) {
  await store.transaction(async (manager) => {
    await manager.query('SELECT 1');
    await visits.save({ id }); // expect: typeorm-transaction-client-escape
  });
}

export async function recordVisitInTransaction(id: number) {
  await store.transaction(async (manager) => {
    await manager.query('SELECT 1');
    await manager.withRepository(visits).save({ id }); // clean: typeorm-transaction-client-escape
  });
}
