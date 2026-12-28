import { Pool } from 'pg';
declare const pool: Pool;
export async function run() {
  return (await pool.connect()).query('SELECT 1');
}