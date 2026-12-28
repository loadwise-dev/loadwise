import crypto from 'crypto';
export async function derive(password: string, salt: Buffer) {
  const key = crypto.scryptSync(password, salt, 64);
  return key;
}