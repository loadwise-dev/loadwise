import { Pool } from 'pg';
import { createClient } from 'redis';
import type { Router } from 'express';
declare const router: Router;
router.get('/users', async () => {
  const client = createClient();
  await client.connect();
  await client.quit();
});