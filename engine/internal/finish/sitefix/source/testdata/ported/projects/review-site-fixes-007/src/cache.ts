import { Redis } from 'ioredis';
declare const redis: Redis;
export const sessionKeys = await redis.keys('session:*');
