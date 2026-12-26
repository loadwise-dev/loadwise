import { Pool } from 'pg';
declare function audit(pool: Pool): Promise<void>;
export async function run(pool: Pool) {
  await pool.query('BEGIN');
  await pool.query('ROLLBACK TO SAVEPOINT pt');
  await pool.query('COMMIT');
}