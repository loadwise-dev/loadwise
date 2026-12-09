// Rows-plus-total calls. Positives keep only the rows, so the COUNT query runs for nothing;
// negatives use the total.
import { EntityManager } from '@mikro-orm/core';
import { Model } from 'objection';
import { Model as SequelizeModel } from 'sequelize';

class Order extends SequelizeModel {
  id!: number;
}
class Invoice {
  id!: number;
}
class Customer extends Model {
  id!: number;
}
declare const em: EntityManager;

export async function openOrders() {
  const { rows } = await Order.findAndCountAll({ where: { open: true }, limit: 20 }); // expect: orm-unused-count
  return rows;
}

export async function openOrdersWithTotal() {
  const { rows, count } = await Order.findAndCountAll({ where: { open: true }, limit: 20 }); // clean: orm-unused-count
  return { rows, count };
}

export async function invoices() {
  const [items] = await em.findAndCount(Invoice, {}, { limit: 20 }); // expect: orm-unused-count
  return items;
}

export async function invoicesWithTotal() {
  const [items, total] = await em.findAndCount(Invoice, {}, { limit: 20 }); // clean: orm-unused-count
  return { items, total };
}

export async function customers() {
  const { results } = await Customer.query().where('active', true).page(0, 20); // expect: orm-unused-count
  return results;
}

export async function customersWithTotal() {
  const { results, total } = await Customer.query().where('active', true).page(0, 20); // clean: orm-unused-count
  return { results, total };
}
