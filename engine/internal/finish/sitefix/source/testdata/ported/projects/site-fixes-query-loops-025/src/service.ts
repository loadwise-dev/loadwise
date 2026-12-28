import { DataSource, IsNull, Repository } from 'typeorm';
type Role = { id: number, name: string, clinicId: number | null };
declare const repo: Repository<Role>;
export async function load(entries: { id: number }[]) {
  for (const entry of entries) console.log(await repo.find({ where: { clinicId: entry.id }, skip: 10 }));
  for (const entry of entries) {
    await repo.save({ id: entry.id, name: 'x', clinicId: entry.id });
    console.log(await repo.find({ where: { clinicId: entry.id } }));
  }
}