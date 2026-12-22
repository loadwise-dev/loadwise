import type { Pool } from 'pg';
type Item = { userId: number };
export async function load(pool: Pool, items: Item[]) {
  for (const item of items) {
    const { rows } = await pool.query('SELECT id, label FROM users WHERE id = $1', [item.userId]);
    console.log(rows);
  }
}