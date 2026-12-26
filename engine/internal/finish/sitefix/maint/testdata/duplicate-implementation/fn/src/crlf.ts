import { resolve } from 'node:path';

export function headline(value: string): string {
  const trimmed = value.trim();
  if (!trimmed) return '';
  return trimmed[0].toUpperCase() + trimmed.slice(1);
}

export const root = resolve('.');
