import { DatabaseSync } from 'node:sqlite'; // clean: data-access-boundary

export function readCount(source: string | DatabaseSync) {
  const database = typeof source === 'string' ? new DatabaseSync(source) : source;
  try {
    const row = database.prepare('SELECT count(*) AS total FROM tickets').get();
    return Number(row?.total);
  } finally {
    if (typeof source === 'string') database.close();
  }
}
