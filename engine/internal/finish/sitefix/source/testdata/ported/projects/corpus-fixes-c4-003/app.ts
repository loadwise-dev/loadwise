import { scryptSync } from 'node:crypto';

export async function derive(password: string, salt: string) {
  return scryptSync(password, salt, 64);
}
