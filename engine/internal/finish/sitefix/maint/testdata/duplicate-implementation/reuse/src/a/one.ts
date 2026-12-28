import { inspect } from 'node:util';

export const shown = inspect(1);

export class One {
  public render(value: string): string {
    return inspect(value).trim();
  }
}
