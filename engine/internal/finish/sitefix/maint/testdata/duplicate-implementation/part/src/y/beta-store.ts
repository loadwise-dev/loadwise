import { format, inspect } from 'node:util';

export const shown = inspect(2);

export class BetaStore {
  private label(value: string): string {
    const text = format('%s', value);
    return text.trim();
  }

  read(value: string): string {
    return this.label(value);
  }
}
