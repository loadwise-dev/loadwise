import * as bcrypt from 'bcrypt';
export async function seed(keys: string[], roleId: string | null) {
  const owners = keys.map((key) => ({
    id: key,
    password: bcrypt.hashSync(key, 10),
    roleId: roleId ?? null,
  }));
  return owners;
}