// Password storage helpers. Fast digests are fine for checksums but not for passwords.
import bcrypt from 'bcrypt';
import crypto from 'node:crypto';

export function hashPasswordLegacy(password: string) {
  return crypto.createHash('md5').update(password).digest('hex'); // expect: weak-password-hash
}

export function hashPasswordSha(password: string, salt: string) {
  const digest = crypto.createHash('sha256').update(salt + password); // expect: weak-password-hash
  return digest.digest('hex');
}

export async function hashPassword(password: string) {
  return bcrypt.hash(password, 12); // clean: weak-password-hash
}

export function hashPasswordScrypt(password: string, salt: Buffer) {
  return crypto.scryptSync(password, salt, 64).toString('hex'); // clean: weak-password-hash
}

export function hashPasswordPbkdf2(password: string, salt: Buffer) {
  return crypto.pbkdf2Sync(password, salt, 10_000, 64, 'sha512'); // expect: weak-password-hash
}

export function hashPasswordPbkdf2Strong(password: string, salt: Buffer) {
  return crypto.pbkdf2Sync(password, salt, 600_000, 32, 'sha256'); // clean: weak-password-hash
}

export function fileChecksum(contents: Buffer) {
  return crypto.createHash('sha256').update(contents).digest('hex'); // clean: weak-password-hash
}

export function etagFor(body: string) {
  return crypto.createHash('md5').update(body).digest('hex'); // clean: weak-password-hash
}
