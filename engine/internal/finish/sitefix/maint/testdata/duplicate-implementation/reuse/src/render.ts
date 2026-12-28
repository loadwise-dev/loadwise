import { inspect } from 'node:util';

export function render(value: string): string {
  return inspect(value).trim();
}
