import { Pool } from 'pg';
import { createClient } from 'redis';
import type { Router } from 'express';
declare const router: Router;
router.get('/users', async () => {
  const pool = new Pool({ max: later });
  return pool.query('SELECT 1');
});
const later = 5;