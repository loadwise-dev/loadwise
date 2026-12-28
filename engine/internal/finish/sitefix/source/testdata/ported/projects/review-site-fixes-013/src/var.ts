import { Redis } from 'ioredis';
declare const redis: Redis;
if (redis) { var keys = await redis.keys('*'); }
export { keys };