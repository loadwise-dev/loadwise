import { DataSource, IsNull, Repository } from 'typeorm';
type Role = { id: number, name: string, clinicId: number | null };
type Clinic = { id: number, staff: number };
declare class RoleEntity {}
export async function seed(ds: DataSource, clinics: Clinic[], repo: Repository<Role>, names: string[]) {
  for (const clinic of clinics) {
    if (clinic.staff === 0 || (await ds.getRepository<Role>(RoleEntity).count({ where: { clinicId: clinic.id } })) > 0) continue;
    console.log(clinic);
  }
  for (const name of names) {
    const known = await repo.existsBy({ name, clinicId: IsNull() });
    console.log(known);
  }
}