import type { Database } from 'drizzle-orm/pg-core/db';
import { eq } from 'drizzle-orm';
import { invoices } from '@app/schema';
import { tenant } from '@app/auth';
export async function run(db: Database, customers: { id: object }) {
  const tenantId = tenant();
  await db.select().from(invoices).leftJoin(customers, eq(invoices.id, customers.id));
  await db.select().from(invoices).innerJoin(customers, eq(invoices.id, customers.id));
}