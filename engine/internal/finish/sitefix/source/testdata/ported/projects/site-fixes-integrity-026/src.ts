import { Pool } from 'pg';
export async function transfer(pool: Pool, from: number, to: number) {
  await pool.query('BEGIN');
  await pool.query('UPDATE accounts SET balance = balance - 1 WHERE id = $1', [from]);
  await pool.query('UPDATE accounts SET balance = balance + 1 WHERE id = $1', [to]);
  await pool.query('COMMIT');
  await pool.query('SELECT 1');
}