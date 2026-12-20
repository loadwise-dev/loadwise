import { other } from './c';

export function retain(value: number): number {
  // Doubles the value.
  const result = value * 2; /* twice */
  return result;
}

export const used = other;
