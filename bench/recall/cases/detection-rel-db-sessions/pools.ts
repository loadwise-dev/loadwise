// Pools built by an ORM and statements that need one connection. Positives wait forever or split a session over the pool; negatives set a timeout or keep one connection.
import { DataSource } from 'typeorm';
import { drizzle } from 'drizzle-orm/node-postgres';
import mysql from 'mysql2/promise';

const url = String(process.env.DATABASE_URL);

export const appSource = new DataSource({ type: 'postgres', url }); // expect: pool-without-connection-timeout

export const jobSource = new DataSource({ type: 'postgres', url, connectTimeoutMS: 5000 }); // clean: pool-without-connection-timeout

export const db = drizzle(url); // expect: pool-without-connection-timeout

const replica = { connectionString: url, connectionTimeoutMillis: 5000 };
export const replicaDb = drizzle({ connection: replica }); // clean: pool-without-connection-timeout

const pool = mysql.createPool({ uri: process.env.MYSQL_URL, connectTimeout: 5000 });

export async function transfer(from: number, to: number, cents: number): Promise<void> {
  await pool.query('START TRANSACTION'); // expect: mysql-session-on-pool
  await pool.query('UPDATE accounts SET balance = balance - ? WHERE id = ?', [cents, from]);
  await pool.query('UPDATE accounts SET balance = balance + ? WHERE id = ?', [cents, to]);
  await pool.query('COMMIT'); // expect: mysql-session-on-pool
}

export async function safeTransfer(from: number, to: number, cents: number): Promise<void> {
  const connection = await pool.getConnection();
  try {
    await connection.query('START TRANSACTION'); // clean: mysql-session-on-pool
    await connection.query('UPDATE accounts SET balance = balance - ? WHERE id = ?', [cents, from]);
    await connection.query('UPDATE accounts SET balance = balance + ? WHERE id = ?', [cents, to]);
    await connection.query('COMMIT');
  } catch (error) {
    await connection.query('ROLLBACK');
    throw error;
  } finally {
    connection.release();
  }
}

export async function runNightly(job: () => Promise<void>): Promise<void> {
  await pool.query("SELECT GET_LOCK('nightly', 10)"); // expect: mysql-session-on-pool
  await job();
  await pool.query("SELECT RELEASE_LOCK('nightly')");
}

export async function countOrders(): Promise<unknown> {
  return pool.query('SELECT COUNT(*) AS total FROM transactions'); // clean: mysql-session-on-pool
}
