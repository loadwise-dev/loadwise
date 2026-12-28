import { Pool } from 'pg';
export async function run(pool: Pool) {
  await pool.query('BEGIN');
  await pool.query(
    `UPDATE t
     SET n = 0
     WHERE id = 1`,
  );
  await pool.query(
    `UPDATE t
     SET n = 1
     WHERE id = 1`,
  );
  await pool.query(
    `UPDATE t
     SET n = 2
     WHERE id = 1`,
  );
  await pool.query('COMMIT');
}