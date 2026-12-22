import type { Repository } from 'typeorm'; // eslint-disable-line
declare const repo: Repository<{ id: number }>;
export async function load(ids: number[]) {
  for (const id of ids) {
    console.log(await repo.findOneBy({ id }));
  }
}