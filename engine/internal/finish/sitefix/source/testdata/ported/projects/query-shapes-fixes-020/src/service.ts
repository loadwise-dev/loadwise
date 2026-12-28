import { RedisClient } from 'redis';
export async function hit(redis: RedisClient, key: string) {
  const count = await redis.incr(key);
  await redis.expire(key, 60);
  return count;
}
export async function gated(redis: RedisClient, key: string) {
  const count = await redis.incr(key);
  if (count === 1) await redis.pexpire(key, 60_000);
  return count;
}