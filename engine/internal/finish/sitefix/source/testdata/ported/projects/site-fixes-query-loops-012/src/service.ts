import type { Redis } from 'ioredis';
declare const redis: Redis & { [name: string]: (key: string) => Promise<string | null> };
export async function load(ids: string[]) {
  for (const id of ids) {
    const cached = await redis.get(`user:${id}`);
    await redis.getDel(`user:${id}:next`);
    console.log(cached);
  }
}