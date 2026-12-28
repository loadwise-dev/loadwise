import { mysqlTable, index, int, varchar } from 'drizzle-orm/mysql-core';
export const orders = mysqlTable(
  'orders',
  { id: int('id'), status: varchar('status', { length: 4096 }) },
  (row) => [
    index('by_id').on(row.id), // keep this index
  ],
);
