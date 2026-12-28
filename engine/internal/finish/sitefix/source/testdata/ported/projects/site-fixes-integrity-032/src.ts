import { Pool } from 'pg';
import { createClient } from 'redis';
import type { Router } from 'express';
declare const router: Router;
router.get('/users', async (request) => {
  const pool = new Pool();
  switch (request.query) {
    case 1:
      const pool = makePool();
      if (request) {
        pool.end();
      }
  }
  return pool.query('SELECT 1');
});