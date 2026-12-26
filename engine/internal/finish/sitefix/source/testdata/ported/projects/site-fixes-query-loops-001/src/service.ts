import { DataSource, IsNull, Repository } from 'typeorm';
type Role = { id: number, name: string, clinicId: number | null };
declare const repo: Repository<Role>;
declare const other: Repository<Role>;
type Entry = { id: number, roleId: number, name: string };
export async function run(entries: Entry[]) {
  for (const entry of entries) {
    try {
      console.log(await repo.findOne({ where: { id: entry.roleId } }));
    } catch {}
  }
  for (const entry of entries) {
    console.log(await repo.findOne({ where: { id: entry.roleId }, lock: { mode: 'pessimistic_write' } }));
  }
  for (const entry of entries) {
    await repo.save({ id: entry.roleId, name: entry.name, clinicId: null });
    console.log(await repo.findOne({ where: { id: entry.roleId } }));
  }
  for (const entry of entries) {
    const live = await repo.existsBy({ name: entry.name, clinicId: IsNull() });
    if (!live) await repo.save({ id: entry.id, name: entry.name, clinicId: null });
  }
  for (const entry of entries) {
    await other.save({ id: entry.id, name: entry.name, clinicId: null });
    console.log(await repo.findOne({ where: { id: entry.id } }));
  }
}