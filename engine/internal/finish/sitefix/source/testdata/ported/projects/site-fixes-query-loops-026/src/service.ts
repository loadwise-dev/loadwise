import type { Redis } from 'ioredis';
import type { RedisClientType } from 'redis';
declare const redis: RedisClientType;
export async function load(ids: string[]) {
  for (const id of ids) {
    const cached = await redis.get(`user:${id}`);
    console.log(cached);
  }
}