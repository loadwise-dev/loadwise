import { Repository } from 'typeorm';
declare const repo: Repository<{ id: number }>;
export async function load(emails: string[]) {
  for (const email of emails) {
    const found = await repo.findOneBy({ email });
    console.log(found);
  }
}