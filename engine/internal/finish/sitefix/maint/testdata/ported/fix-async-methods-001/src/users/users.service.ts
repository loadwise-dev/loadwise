import type { Source } from '../source';
export class UsersService {
  private async loadValue(source: Source, key: string): Promise<number> {
    const found = await source.get(key);
    if (found === undefined) return 0;
    return found + 1;
  }

  async read(source: Source) {
    return await this.loadValue(source, 'a');
  }
}
