import { Pool } from 'pg';
import { createClient } from 'redis';
import type { Router } from 'express';
declare const router: Router;
router.get('/users', async (request) => {
  const pool = new Pool(request.query);
  return pool.query('SELECT 1');
});