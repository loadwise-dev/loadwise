import { format, inspect } from 'node:util';

function label(): string {
  return inspect(1);
}

export class AlphaStore {
  private label(value: string): string {
    const text = format('%s', value);
    return text.trim();
  }

  read(value: string): string {
    return this.label(value) + label();
  }
}
