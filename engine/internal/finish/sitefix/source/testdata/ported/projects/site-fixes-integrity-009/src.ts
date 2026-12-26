import type { Database } from 'drizzle-orm/pg-core/db';
import { eq } from 'drizzle-orm';
import { packages } from './schema';
import { other } from './other';




export async function run(db: Database) {
  await db.update(packages).set({ mostPopular: false });




  await db.update(packages).set({ mostPopular: false });




  await db.update(packages).set({ mostPopular: false });
}