import { mysqlTable, index, int, varchar } from 'drizzle-orm/mysql-core';
export const orders = mysqlTable(
  'orders',
  { id: int('id'), status: varchar('status', { length: 24 }) },
  (row) => [
    index('by_id').on(row.status, row.id), // keep this index
  ],
);
