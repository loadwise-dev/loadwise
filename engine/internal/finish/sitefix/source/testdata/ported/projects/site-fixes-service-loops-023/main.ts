import Redis from 'ioredis';
declare const redis: Redis;
declare function persist(key: string): Promise<void>;

async function record(key: string) { await persist(key); }
async function forward(key: string) { await record(key); }
async function invalidate(key: string) {
  await redis.del(key);
  await forward(key);
}
export async function run(keys: string[]) {
  for (const key of keys) await invalidate(key);
}
