import type { Pool } from 'pg';
export async function read(pool: Pool) {
  const first = (await pool.query('SELECT * FROM items WHERE id > $1 ORDER BY id;', [5])).rows[0];
  const total = (await pool.query('select id from items where active = $1', [true])).rows.length;
  return [first, total];
}