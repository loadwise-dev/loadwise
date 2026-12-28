import * as crypto from 'node:crypto';
export async function derive(password: string, salt: Buffer) {
  return crypto.pbkdf2Sync(password, salt, 1000, 32, 'sha256');
}