import { Pool } from 'pg';
export async function run(pool: Pool) {
  await pool.query('BEGIN');
  await pool.query('UPDATE t SET n = 1');
  return pool.query('COMMIT');
}
