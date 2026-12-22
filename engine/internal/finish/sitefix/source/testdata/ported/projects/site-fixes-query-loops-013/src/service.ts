import type { Pool } from 'pg';
export async function load(pool: Pool, ids: number[]) {
  for (const id of ids) {
    console.log((await pool.query('SELECT label FROM users WHERE id = $1', [id])).rows);
  }
  for (const id of ids) {
    console.log((await pool.query('SELECT * FROM users WHERE id = $1 AND active = $2', [id, true])).rows);
  }
}