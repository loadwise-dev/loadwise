import type { Redis } from 'ioredis';
declare const redis: Redis;
export async function run(names: string[], go: boolean) {
  if (go) await Promise.all(names.map((key) => redis.del(key)));
}
