import { b } from './dep';

function pad(value: string): string {
  const padded = value.padStart(4);
  return padded;
}

export const y = pad(b);
