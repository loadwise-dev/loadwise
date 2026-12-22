import { mysqlTable, index, int, varchar } from './custom-schema';
export const orders = mysqlTable(
  'orders',
  { id: int('id'), status: varchar('status', { length: 24 }) },
  (row) => [
    index('by_id').on(row.id), // keep this index
  ],
);
