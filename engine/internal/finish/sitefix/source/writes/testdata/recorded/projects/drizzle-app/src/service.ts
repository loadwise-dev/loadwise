import { eq, sql } from 'drizzle-orm';
import type { MySql2Database } from 'drizzle-orm/mysql2';
import { items } from './schema';

export async function createItem(db: MySql2Database<Record<string, never>>, name: string) {
  await db.insert(items).values({ name });
  const rows = await db.execute(sql`SELECT LAST_INSERT_ID() as id`);
  const id = (rows as unknown as [{ id: number }[]])[0][0].id;
  return id;
}

export async function deleteItem(db: MySql2Database<Record<string, never>>, id: number) {
  const [existing] = await db.select().from(items).where(eq(items.id, id)).limit(1);
  if (!existing) {
    throw new Error('Item not found');
  }
  await db.delete(items).where(eq(items.id, id));
}
