import * as bcrypt from 'bcrypt';
export async function login(password: string, stored: string) {
  const ok = bcrypt.compareSync(password, stored);
  return ok;
}