import type { Source } from '../source';
export class OrdersService {
  private loadValue(source: Source, key: string): number {
    const found = source.get(key);
    if (found === undefined) return 0;
    return found + 1;
  }

  read(source: Source) {
    return this.loadValue(source, 'a');
  }
}
