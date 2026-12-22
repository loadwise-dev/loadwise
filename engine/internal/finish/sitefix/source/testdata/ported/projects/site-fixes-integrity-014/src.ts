import { Pool } from 'pg';
export async function run(pool: Pool) {
  await pool.query({ ['text']: '/* next */ START /* tx */ TRANSACTION READ ONLY;' });
  await pool.query('SELECT 1');
  await pool.query('COMMIT AND NO CHAIN; -- finished');
}