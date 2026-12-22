import { Pool } from 'pg';
declare const pool: Pool, statement: string;
export async function run(key: number) {
  await (await pool.connect()).query('SELECT pg_advisory_lock($1)', [key]);
  await (await pool.connect()).query('SELECT pg_advisory_unlock($1)', [key]);
  await (await pool.connect()).query('LISTEN job_ready');
  await (await pool.connect()).query('UNLISTEN job_ready');
  await (await pool.connect()).query('SELECT 1; LISTEN job_ready');
  await (await pool.connect()).query({ text: 'LISTEN job_ready' });
  await (await pool.connect()).query(statement);
}