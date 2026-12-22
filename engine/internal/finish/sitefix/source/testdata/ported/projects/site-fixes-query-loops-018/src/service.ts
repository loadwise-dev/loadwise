import { DataSource, IsNull, Repository } from 'typeorm';
type Role = { id: number, name: string, clinicId: number | null };
declare const repo: Repository<Role>;
const PLANS = [{ name: 'a' }];
declare const byCode: ReadonlyMap<string, { name: string }>;
export async function seed() {
  for (const [index, plan] of PLANS.entries()) {
    const role = await repo.findOne({ where: { name: plan.name } });
    console.log(index, role);
  }
  for (const [code, plan] of byCode.entries()) {
    const role = await repo.findOne({ where: { name: plan.name } });
    console.log(code, role);
  }
}