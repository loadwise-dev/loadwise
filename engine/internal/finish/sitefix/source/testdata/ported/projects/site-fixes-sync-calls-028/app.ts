import * as bcrypt from 'bcrypt';
export async function seed(keys: string[]) {
  const build = () => keys.map((key) => bcrypt.hashSync(key, 10));
  return build();
}