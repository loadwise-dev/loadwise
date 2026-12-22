import { mysqlTable, index, int, varchar } from 'drizzle-orm/mysql-core';
export const orders = mysqlTable(
  'orders',
  { id: int('id'), status: varchar('status', { length: 24 }) },
  (row) => [
    ...extraIndexes(row), // keep this index
  ],
);
