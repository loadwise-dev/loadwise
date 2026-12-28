import { Pool } from 'pg';
const pool = new Pool();

export async function transfer(from: string, to: string, amount: number) {
  await pool.query('BEGIN');
  await pool.query('UPDATE accounts SET balance = balance - $1 WHERE id = $2', [amount, from]);
  await pool.query('UPDATE accounts SET balance = balance + $1 WHERE id = $2', [amount, to]);
  await pool.query('COMMIT');
}

export async function withRollback(id: string) {
  try {
    await pool.query('BEGIN');
    await pool.query('DELETE FROM a WHERE id = $1', [id]);
    await pool.query('COMMIT');
  } catch (error) {
    await pool.query('ROLLBACK');
    throw error;
  }
}

export async function usedLater(id: string) {
  await pool.query('BEGIN');
  const result = await pool.query('SELECT 1');
  await pool.query('COMMIT');
  return result;
}

export async function notAwaited() {
  await pool.query('BEGIN');
  pool.query('SELECT 1');
  await pool.query('COMMIT');
}

export async function helperUse(helper: (p: Pool) => void) {
  await pool.query('BEGIN');
  helper(pool);
  await pool.query('COMMIT');
}
