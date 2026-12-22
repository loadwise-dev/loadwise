import { Redis } from 'ioredis';
export async function hit(redis: Redis, key: string) {
  const count = await redis.incr(key);
  await redis.expire(key, count * 60);
  return count;
}