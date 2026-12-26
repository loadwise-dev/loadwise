import { hashSync, compareSync, genSaltSync } from 'bcrypt';
import * as bcryptjs from 'bcryptjs';

export async function hashPassword(pw: string): Promise<string> {
  return hashSync(pw, 10);
}

export async function checkPassword(pw: string, digest: string): Promise<boolean> {
  return compareSync(pw, digest);
}

export async function makeSalt(): Promise<string> {
  return genSaltSync(12);
}

export async function hashMany(passwords: string[]): Promise<string[]> {
  return passwords.map((pw) => hashSync(pw, 10));
}

export async function hashDefault(pw: string): Promise<string> {
  return bcryptjs.hashSync(pw);
}
