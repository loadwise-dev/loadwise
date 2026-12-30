import { eq, inArray, sql } from 'drizzle-orm';
import { int, mysqlTable, varchar } from 'drizzle-orm/mysql-core';
import type { MySql2Database } from 'drizzle-orm/mysql2';

const customers = mysqlTable('customers', {
  id: int('id').autoincrement(),
  name: varchar('name', { length: 128 }),
});

export async function createCustomer(db: MySql2Database, name: string) {
  await db.insert(customers).values({ name });
  const result = await db.execute(sql`SELECT LAST_INSERT_ID() AS id`); // expect: drizzle-last-insert-id
  return (result[0] as { id: number }[])[0].id;
}

export async function createAndReturnId(db: MySql2Database, name: string) {
  const [result] = await db.insert(customers).values({ name }); // clean: drizzle-last-insert-id
  return result.insertId;
}

export async function loadCustomers(db: MySql2Database, ids: number[]) {
  const names: string[] = [];
  for (const id of ids) {
    const [customer] = await db.select().from(customers).where(eq(customers.id, id)); // expect: drizzle-query-in-loop
    if (customer) names.push(customer.name);
  }
  return names;
}

export async function loadCustomersInParallel(db: MySql2Database, ids: number[]) {
  return Promise.all(
    ids.map((id) => db.select().from(customers).where(eq(customers.id, id))), // expect: drizzle-query-in-loop
  );
}

export async function loadCustomersTogether(db: MySql2Database, ids: number[]) {
  return db.select().from(customers).where(inArray(customers.id, ids)); // clean: drizzle-query-in-loop
}
