import { Pool } from 'pg';
import { createClient } from 'redis';
import type { Router } from 'express';
declare const router: Router;
router.get('/users', async () => {
  const pool = new Pool();
  const Shadow = class pool {
    static {
      pool.end();
    }
  };
  return pool.query('SELECT 1');
});