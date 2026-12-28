import { DataSource, IsNull, Repository } from 'typeorm';
type Role = { id: number, name: string, clinicId: number | null };
declare const ROLES: { name: string }[];
declare const roleRepo: Repository<Role>;
export async function seed() {
  for (const roleData of ROLES) {
    const existing = await roleRepo.findOne({ where: { name: roleData.name, clinicId: IsNull() }, relations: { permissions: true } });
    if (!existing) await roleRepo.save({ id: 0, name: roleData.name, clinicId: null });
  }
}