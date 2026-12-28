import { Redis } from 'ioredis';
export async function hit(redis: Redis, key: string, limit: number) {
  const count = await redis.incr(key);
  await redis.expire(key, 60);
  return count > limit;
}