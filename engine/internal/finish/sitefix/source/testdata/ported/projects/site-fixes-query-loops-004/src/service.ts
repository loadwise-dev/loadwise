import type { Redis } from 'ioredis';
declare const redis: Redis;
export async function walk(ids: string[]) {
  let next = 'start';
  for (const id of ids) {
    next = (await redis.get(next + id)) ?? 'start';
  }
}