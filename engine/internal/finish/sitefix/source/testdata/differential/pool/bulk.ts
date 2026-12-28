export async function bulk(pool: import("pg").Pool) {
  await pool.query('BEGIN');
  await pool.query('UPDATE t SET n = n + 1 WHERE id = 0');
  await pool.query('UPDATE t SET n = n + 1 WHERE id = 1');
  await pool.query('UPDATE t SET n = n + 1 WHERE id = 2');
  await pool.query('UPDATE t SET n = n + 1 WHERE id = 3');
  await pool.query('UPDATE t SET n = n + 1 WHERE id = 4');
  await pool.query('UPDATE t SET n = n + 1 WHERE id = 5');
  await pool.query('UPDATE t SET n = n + 1 WHERE id = 6');
  await pool.query('UPDATE t SET n = n + 1 WHERE id = 7');
  await pool.query('UPDATE t SET n = n + 1 WHERE id = 8');
  await pool.query('UPDATE t SET n = n + 1 WHERE id = 9');
  await pool.query('UPDATE t SET n = n + 1 WHERE id = 10');
  await pool.query('UPDATE t SET n = n + 1 WHERE id = 11');
  await pool.query('COMMIT');
}
