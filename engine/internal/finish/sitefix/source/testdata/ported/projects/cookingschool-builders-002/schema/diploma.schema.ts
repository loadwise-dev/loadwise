import { mysqlTable, index, int, varchar } from 'drizzle-orm/mysql-core';
export const diplomas = mysqlTable(
  'diplomas',
  { id: int('id'), status: varchar('status', { length: 50 }), createdAt: int('created_at') },
  (table) => [
    index('status_idx').on(table.createdAt),
  ],
);
