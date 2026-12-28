export async function chained(pool) {
  await pool.query('BEGIN');
  await pool.query('COMMIT AND CHAIN');
}

export async function savepoint(pool) {
  await pool.query('BEGIN');
  await pool.query('SAVEPOINT a');
  await pool.query('COMMIT');
}

export async function twoTransactions(pool) {
  await pool.query('BEGIN');
  await pool.query('COMMIT');
  await pool.query('BEGIN');
  await pool.query('COMMIT');
}

export const arrow = async (pool) => {
  await pool.query('START TRANSACTION');
  await pool.query("INSERT INTO t VALUES ('é😀')");
  await pool.query('END');
};
