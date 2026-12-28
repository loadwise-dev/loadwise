import { Repository } from 'typeorm';
declare const repo: Repository<object>;
export async function list() {
  const total = await repo.count();
  // one page of rows
  const items = await repo.find({ skip: 0, take: 10 });
  return { items, total };
}
