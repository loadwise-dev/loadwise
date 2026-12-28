import {
  other,
} from './names.js';

export function upper(value: string): string {
  const trimmed = value.trim();
  if (!trimmed) return '';
  return trimmed[0].toUpperCase() + trimmed.slice(1);
}

export const used = other;
