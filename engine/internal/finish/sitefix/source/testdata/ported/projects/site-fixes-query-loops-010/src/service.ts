import type { Repository } from 'typeorm';
import { readFileSync } from 'node:fs';
declare const repo: Repository<{ id: number }>;
export async function load(ids: number[]) {
  readFileSync('x');
  for (const id of ids) {
    console.log(await repo.findOneBy({ id }));
  }
}