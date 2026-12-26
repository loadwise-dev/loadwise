import type { Redis } from 'ioredis';
declare const redis: Redis;
export async function run(names: string[], sessions: { token: string }[]) {
  await Promise.all(names.splice(0).map((key) => redis.del(key)));
  await Promise.all(names.map((key) => redis.set(key, 'stale', 'EX', 60)));
  for (const { token } of sessions) {
    if (!token) continue;
    const raw = await redis.get(token);
    console.log(raw);
  }
  for (const { token } of sessions) {
    const raw = await redis.get(token);
    if (raw) await redis.eval('return 1', 1, token);
  }
}