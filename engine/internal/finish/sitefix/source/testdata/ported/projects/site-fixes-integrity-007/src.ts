import type { Database } from 'drizzle-orm/pg-core/db';
import { invoices } from '@app/schema';
declare function audit(): void;
export async function run(db: Database) {
  await db.update(invoices).set({ archived: true }).where(void audit());
  await db.update(invoices).set({ archived: true }).where(undefined);
}