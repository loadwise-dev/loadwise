import type { Client, Pool } from 'pg';
import type { DataSource } from 'typeorm';

export async function archiveEntries(pool: Pool): Promise<void> {
  await pool.query('BEGIN'); // expect: pg-transaction-on-pool
  await pool.query('UPDATE entries SET archived = true WHERE settled');
  await pool.query('COMMIT'); // The BEGIN finding already covers this transaction.
}

export async function archiveOnConnection(client: Client): Promise<void> {
  await client.query('BEGIN'); // clean: pg-transaction-on-pool
  try {
    await client.query('UPDATE entries SET archived = true WHERE settled');
    await client.query('COMMIT'); // clean: pg-transaction-on-pool
  } catch (error) {
    await client.query('ROLLBACK'); // clean: pg-transaction-on-pool
    throw error;
  }
}

export async function reserveLedger(pool: Pool): Promise<void> {
  await pool.query('SELECT pg_advisory_lock(42)'); // expect: pg-advisory-lock-session
}

export async function archiveUnderLock(client: Client): Promise<void> {
  await client.query('SELECT pg_advisory_lock(42)'); // clean: pg-advisory-lock-session
  try {
    await client.query('UPDATE entries SET archived = true WHERE settled');
  } finally {
    await client.query('SELECT pg_advisory_unlock(42)');
  }
}

export async function subscribeThroughPool(pool: Pool): Promise<void> {
  await pool.query('LISTEN entry_created'); // expect: pg-listen-session
}

export async function subscribeOnConnection(client: Client): Promise<void> {
  await client.query('LISTEN entry_created'); // clean: pg-listen-session
}

export async function listBalances(source: DataSource): Promise<unknown[]> {
  const runner = source.createQueryRunner(); // expect: query-runner-not-released
  await runner.connect();
  return runner.query('SELECT balance FROM accounts');
}

export async function listBalancesAndRelease(source: DataSource): Promise<unknown[]> {
  const runner = source.createQueryRunner(); // clean: query-runner-not-released
  try {
    await runner.connect();
    return await runner.query('SELECT balance FROM accounts');
  } finally {
    await runner.release();
  }
}

export async function commitOnPool(pool: Pool): Promise<void> {
  await pool.query('COMMIT'); // expect: pg-transaction-on-pool
}
