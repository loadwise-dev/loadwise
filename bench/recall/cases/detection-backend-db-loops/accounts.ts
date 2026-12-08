// Account jobs on raw drivers and Sequelize. Positives run one statement per item; negatives batch.
import { createPool } from 'mysql2/promise';
import { MongoClient } from 'mongodb';
import postgres from 'postgres';
import { Model } from 'sequelize';

const pool = createPool({ uri: process.env.DATABASE_URL });
const events = new MongoClient(String(process.env.MONGO_URL)).db().collection<{ accountId: string }>('events');
const sql = postgres(process.env.PG_URL);
class AuditEntry extends Model {}

export async function loadAccounts(ids: string[]) {
  const accounts = [];
  for (const id of ids) {
    const [rows] = await pool.query('SELECT id, name FROM accounts WHERE id = ?', [id]); // expect: orm-query-in-loop
    accounts.push(rows[0]);
  }
  return accounts;
}

export async function loadAccountsAtOnce(ids: string[]) {
  const [rows] = await pool.query('SELECT id, name FROM accounts WHERE id IN (?)', [ids]); // clean: orm-query-in-loop
  return rows;
}

export async function lastEvents(accountIds: string[]) {
  return Promise.all(accountIds.map((accountId) => events.findOne({ accountId }))); // expect: orm-query-in-loop
}

export async function eventsByChunk(chunks: string[][]) {
  const found = [];
  for (const chunk of chunks) found.push(...(await events.find({ accountId: { $in: chunk } }).toArray())); // clean: orm-query-in-loop
  return found;
}

export async function touchBalances(ids: number[]) {
  for (const id of ids) await sql`update balances set touched_at = now() where account_id = ${id}`; // expect: orm-query-in-loop
}

export async function touchBalancesAtOnce(chunks: number[][]) {
  for (const chunk of chunks) await sql`update balances set touched_at = now() where account_id = any(${chunk})`; // clean: orm-query-in-loop
}

export async function audit(entries: { action: string }[]) {
  for (const entry of entries) await AuditEntry.create({ action: entry.action }); // expect: orm-query-in-loop
}

export async function auditByChunk(groups: number[][]) {
  for (const group of groups) await AuditEntry.update({ reviewed: true }, { where: { id: group } }); // clean: orm-query-in-loop
}
