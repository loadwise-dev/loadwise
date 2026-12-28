import type { Database } from 'drizzle-orm/pg-core/db';
import { eq as equal } from 'drizzle-orm';
import { invoices as bills } from '@app/schema';
import { tenant } from '@app/auth';
export async function run(db: Database, id: number) {
  const tenantId = tenant();
  await db.select().from(bills).orderBy(bills.id);
  await db.delete(bills).where(equal(bills.id, id));
}