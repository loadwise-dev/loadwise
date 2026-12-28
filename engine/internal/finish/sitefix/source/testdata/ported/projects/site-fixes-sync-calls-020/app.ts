import { hashSync } from 'bcryptjs';
export async function register(password: string) {
  return hashSync(password);
}