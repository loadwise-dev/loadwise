import type { Database } from 'drizzle-orm/pg-core/db';
import { invoices } from '@app/schema';
export async function archiveAll(db: Database) {
  await db.update(invoices).set({ archived: true });
}