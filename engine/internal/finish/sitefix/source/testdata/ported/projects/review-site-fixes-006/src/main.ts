import { CacheService } from './cache.js';
export class Invalidator {
  constructor(private cache: CacheService) {}
  async run(keys: string[], go: boolean) {
    if (go) for (const key of keys) await this.cache.invalidate(key);
  }
}
