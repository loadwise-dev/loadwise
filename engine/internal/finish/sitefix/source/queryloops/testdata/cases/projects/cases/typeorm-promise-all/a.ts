import { Repository } from 'typeorm';
export async function run(ids: string[]) {
  const users = await Promise.all(ids.map((id) => repo.findOneBy({ id })));
  return users;
}
