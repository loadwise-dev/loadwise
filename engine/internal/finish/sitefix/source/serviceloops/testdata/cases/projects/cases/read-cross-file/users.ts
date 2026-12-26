import { Repository } from 'typeorm';

export async function findUser(id: string) {
  return repo.findOneBy({ id });
}
