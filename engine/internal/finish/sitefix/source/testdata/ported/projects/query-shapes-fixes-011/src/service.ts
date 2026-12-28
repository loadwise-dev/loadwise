import { Redis } from 'ioredis';
export async function hit(redis: Redis, key: string) {
  const count = await redis.incr(key);
  // one minute
  await redis.expire(key, 60);
}