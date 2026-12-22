import { Pool } from 'pg';
declare function audit(pool: Pool): Promise<void>;
export async function run(pool: Pool) {
  await pool.query('BEGIN');
  const { rows } = await pool.query('SELECT 1');
  await pool.query('COMMIT');
  return rows;
}