import * as bcrypt from 'bcrypt';
export async function seed(keys: string[], log: (key: string) => void) {
  return keys.map((key) => ({ password: bcrypt.hashSync(key, 10), logged: log(key) }));
}