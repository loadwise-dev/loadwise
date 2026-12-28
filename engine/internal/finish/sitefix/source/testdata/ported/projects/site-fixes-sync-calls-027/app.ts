import { hashSync } from 'bcrypt';
const lib = { hashSync };
export async function register(password: string) {
  return lib.hashSync(password, 10);
}