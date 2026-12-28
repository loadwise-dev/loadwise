import { Pool } from 'pg';
import type { Router } from 'express';
declare const router: Router;
const connectionString = process.env.DATABASE_URL;

// Lists users.
router.get('/users', async () => {
  const pool = new Pool({ connectionString, max: 5 });
  const { rows } = await pool.query('SELECT id FROM users');
  await pool.end();
  return rows;
});