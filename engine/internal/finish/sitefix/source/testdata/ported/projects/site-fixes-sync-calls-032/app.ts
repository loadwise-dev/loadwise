import { hashSync } from 'bcrypt';
export async function register(password: string) {
  return hashSync(password, 10);
}