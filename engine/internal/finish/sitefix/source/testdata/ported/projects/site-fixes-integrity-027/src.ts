import type { Database } from 'drizzle-orm/pg-core/db';
import { invoices } from '@app/schema';
export async function run(db: Database) {
  await db.delete(invoices);
  await db.update(invoices).set({ paid: true }).returning();
}