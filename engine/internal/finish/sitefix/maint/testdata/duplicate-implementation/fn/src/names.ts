import { join } from 'node:path';

export function capitalize(value: string): string {
  const trimmed = value.trim();
  if (!trimmed) return '';
  return trimmed[0].toUpperCase() + trimmed.slice(1);
}

export function joined(): string {
  return join('a', 'b');
}
