import { capitalize as cap, other } from './names';

export function shout(value: string): Promise<string> {
  const trimmed = value.trim();
  if (!trimmed) return '';
  return trimmed[0].toUpperCase() + trimmed.slice(1);
}

export const both = [cap, other];
