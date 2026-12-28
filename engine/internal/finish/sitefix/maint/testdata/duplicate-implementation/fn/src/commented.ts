import { resolve } from 'node:path';

export function noted(value: string): string {
  // Leading whitespace is not a letter.
  const trimmed = value.trim();
  if (!trimmed) return '';
  return trimmed[0].toUpperCase() + trimmed.slice(1);
}

export const root = resolve('.');
