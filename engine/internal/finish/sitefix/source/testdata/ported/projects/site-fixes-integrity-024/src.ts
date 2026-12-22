import type { Database } from 'drizzle-orm/pg-core/db';
import { invoices as bills } from '@app/schema';
import { tenant } from '@app/auth'; // eslint-disable-line
export async function run(db: Database) {
  const tenantId = tenant();
  await db.delete(bills);
}