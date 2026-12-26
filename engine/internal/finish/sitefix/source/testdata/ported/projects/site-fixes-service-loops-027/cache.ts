import Redis from 'ioredis';
export class CacheService {
  constructor(private redis: Redis) {}
  async invalidate(key: string) { await this.redis.del(key); }
}
