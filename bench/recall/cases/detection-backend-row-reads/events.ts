// Event log on the MongoDB driver and postgres.js. The positives read one document or test for
// existence through whole reads and counts; the negatives limit the work in the query.
import type { Db } from 'mongodb';
import postgres from 'postgres';

declare const db: Db;
const events = db.collection<{ kind: string; at: Date }>('events');
const sql = postgres();

export async function latest(kind: string) {
  return (await events.find({ kind }).sort({ at: -1 }).toArray())[0]; // expect: orm-first-materialization
}

export async function latestLimited(kind: string) {
  return (await events.find({ kind }).sort({ at: -1 }).limit(1).toArray())[0]; // clean: orm-first-materialization
}

export async function seen(kind: string) {
  return (await events.countDocuments({ kind })) > 0; // expect: orm-count-for-existence
}

export async function seenOnce(kind: string) {
  return (await events.countDocuments({ kind }, { limit: 1 })) > 0; // clean: orm-count-for-existence
}

export async function newestAccount() {
  const [account] = await sql`select * from accounts order by created_at desc`; // expect: pg-first-materialization
  return account;
}

export async function account(email: string) {
  const [match] = await sql`select * from accounts where email = ${email}`; // clean: pg-first-materialization
  return match;
}
