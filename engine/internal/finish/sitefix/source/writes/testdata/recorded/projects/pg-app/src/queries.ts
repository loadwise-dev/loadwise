import { Pool } from 'pg';

const pool = new Pool();

export async function findUserByEmail(email: string) {
  return pool.query(`SELECT id, email FROM users WHERE email = '${email}'`);
}

export async function findOrdersByStatusAndLimit(status: string, limit: number) {
  return pool.query(`SELECT id FROM orders WHERE status = '${status}' LIMIT ${limit}`);
}

export async function findByTable(tableName: string, id: number) {
  return pool.query(`SELECT * FROM ${tableName} WHERE id = ${id}`);
}
