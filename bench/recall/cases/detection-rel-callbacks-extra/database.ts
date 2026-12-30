import { eq } from 'drizzle-orm';
import { pgTable, serial, varchar, type PgDatabase } from 'drizzle-orm/pg-core';

const books = pgTable('books', {
  id: serial('id').primaryKey(),
  title: varchar('title'),
});

export async function renameBook(database: PgDatabase, title: string) {
  await database.update(books).set({ title }); // expect: drizzle-unfiltered-write
}

export async function renameOneBook(database: PgDatabase, id: number, title: string) {
  await database.update(books).set({ title }).where(eq(books.id, id)); // clean: drizzle-unfiltered-write
}

export async function removeBook(database: PgDatabase, id: number) {
  // expect-next: drizzle-write-preflight
  const [book] = await database.select().from(books).where(eq(books.id, id)).limit(1);
  if (!book) throw new Error('Missing book');
  await database.delete(books).where(eq(books.id, id));
}

export async function removeBookOnce(database: PgDatabase, id: number) {
  const [book] = await database.delete(books).where(eq(books.id, id)).returning(); // clean: drizzle-write-preflight
  if (!book) throw new Error('Missing book');
}
