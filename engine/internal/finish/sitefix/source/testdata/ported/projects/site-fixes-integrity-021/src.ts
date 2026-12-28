import { Pool } from 'pg';
export async function save(pool: Pool, id: number) {
  try {
    await pool.query('BEGIN');
    await pool.query('DELETE FROM items WHERE id = $1', [id]);
    await pool.query('COMMIT');
  } catch (failure) {
    await pool.query('ROLLBACK');
    throw failure;
  }
}