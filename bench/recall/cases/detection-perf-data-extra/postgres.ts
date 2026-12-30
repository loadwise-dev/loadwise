// A single warehouse uses one connection pool. A bounded page can have its own count and filters.
import { Pool } from 'pg';

const pool = new Pool(); // clean: pool-created-per-request-or-item

export async function countParcels() {
  return (await pool.query('SELECT id FROM parcels')).rows.length; // expect: pg-count-materialization
}

export async function countOnPage() {
  return (await pool.query('SELECT id FROM parcels ORDER BY id LIMIT 20')).rows.length; // clean: pg-count-materialization
}

export async function waiting() {
  return (await pool.query('SELECT * FROM parcels')).rows.filter((parcel) => parcel.status === 'waiting'); // expect: pg-filter-materialization
}

export async function waitingOnPage() {
  return (await pool.query('SELECT * FROM parcels LIMIT 20')).rows.filter((parcel) => parcel.status === 'waiting'); // clean: pg-filter-materialization
}

export async function latest() {
  return (await pool.query('SELECT * FROM parcels')).rows.sort((left, right) => right.id - left.id).slice(0, 3); // expect: pg-top-k-materialization
}

export function latestLimited() {
  return pool.query('SELECT * FROM parcels ORDER BY id DESC LIMIT 3'); // clean: pg-top-k-materialization
}

export async function lostClient() {
  return (await pool.connect()).query('SELECT NOW()'); // expect: pg-unreleased-checkout
}

export async function releasedClient() {
  const client = await pool.connect(); // clean: pg-unreleased-checkout
  try {
    return await client.query('SELECT NOW()');
  } finally {
    client.release();
  }
}

export async function archiveParcels(parcelIds: number[]) {
  for (const parcelId of parcelIds) {
    const batchPool = new Pool(); // expect: pool-created-per-request-or-item
    try {
      await batchPool.query('UPDATE parcels SET archived = true WHERE id = $1', [parcelId]);
    } finally {
      await batchPool.end();
    }
  }
}
