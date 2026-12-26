import { Pool } from 'pg';
import Redis from 'ioredis';

const pool = new Pool();
const redis = new Redis();

export async function loadOrders(userIds: string[]) {
  const all = [];
  for (const userId of userIds) {
    const { rows } = await pool.query('SELECT id, user_id FROM orders WHERE user_id = $1', [userId]);
    all.push(...rows);
  }
  return all;
}

export async function firstOrder() {
  return (await pool.query('SELECT id FROM orders')).rows[0];
}

export async function countOrders() {
  return (await pool.query('SELECT id FROM orders')).rows.length;
}

export async function readKeys(ids: string[]) {
  const out = [];
  for (const id of ids) {
    const val = await redis.get(`user:${id}`);
    out.push(val);
  }
  return out;
}

export async function deleteKeys(keys: string[]) {
  await Promise.all(keys.map((key) => redis.del(key)));
}

export async function setKeys(items: { key: string; value: string }[]) {
  await Promise.all(items.map((item) => redis.set(item.key, item.value)));
}
