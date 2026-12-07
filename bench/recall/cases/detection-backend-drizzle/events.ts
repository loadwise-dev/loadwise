// Event log on Drizzle. The positive lists every event with its JSON payload; the negative selects the list fields.
import { pgTable, serial, varchar, jsonb } from 'drizzle-orm/pg-core';
import { drizzle } from 'drizzle-orm/node-postgres';
import { eq } from 'drizzle-orm';

const db = drizzle(process.env.DATABASE_URL ?? '');
const events = pgTable('events', {
  id: serial('id').primaryKey(),
  kind: varchar('kind'),
  payload: jsonb('payload'),
});

export async function listEvents(kind: string) {
  return db.select().from(events).where(eq(events.kind, kind)); // expect: list-query-overfetch
}

export async function listEventKinds(kind: string) {
  return db.select({ id: events.id, kind: events.kind }).from(events).where(eq(events.kind, kind)); // clean: list-query-overfetch
}
