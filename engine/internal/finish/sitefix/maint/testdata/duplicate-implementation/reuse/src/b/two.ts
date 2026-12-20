import { inspect } from 'node:util';

export const shown = inspect(2);

export class Two {
  public render(value: string): string {
    return inspect(value).trim();
  }
}
