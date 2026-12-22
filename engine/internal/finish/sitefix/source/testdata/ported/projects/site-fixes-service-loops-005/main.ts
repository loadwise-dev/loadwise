import { CacheService } from './cache.js';
export class Invalidator {
  constructor(private cache: CacheService) {}
  async run(keys: string[]) {
    for (const key of keys) {
      await this.cache.invalidate(key); // one at a time on purpose
    }
  }
}
