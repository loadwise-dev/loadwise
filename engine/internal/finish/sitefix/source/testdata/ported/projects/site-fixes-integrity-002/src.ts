import { Pool } from 'pg';
declare function audit(pool: Pool): Promise<void>;
export async function run(pool: Pool) {
  await pool.query('BEGIN');
  await pool.query('SELECT 1; COMMIT; BEGIN');
  await pool.query('COMMIT');
}