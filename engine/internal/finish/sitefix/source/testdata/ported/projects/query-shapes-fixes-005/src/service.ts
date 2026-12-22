import { pgTable, uuid, text, index } from 'drizzle-orm/pg-core';
export const orders = pgTable(
  'orders',
  { tenantId: uuid(), status: text() },
  (table) => ({
    ab: index('ab_idx').on(table.tenantId, table.status),
    a: index('a_idx').on(table.tenantId),
  }),
);
