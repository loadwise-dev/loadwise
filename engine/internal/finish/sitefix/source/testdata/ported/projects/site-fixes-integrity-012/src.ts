import { Pool } from 'pg';
export async function run(pool: Pool) {
  await pool.query('BEGIN');
  await pool.query('COMMIT');
}