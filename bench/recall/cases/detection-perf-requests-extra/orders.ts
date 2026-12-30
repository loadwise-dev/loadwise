import type { DataSource, Repository } from 'typeorm';
import type { Listing } from './catalog.js';

declare const listings: Repository<Listing>;
declare const database: DataSource;

async function loadListing(id: number) {
  return listings.findOne({ where: { id } });
}

export async function orderItems(ids: number[]) {
  const items: Listing[] = [];
  for (const id of ids) {
    const listing = await loadListing(id); // expect: service-query-in-loop
    if (listing) items.push(listing);
  }
  return items;
}

function cachedListing(index: Map<number, Listing>, id: number) {
  return index.get(id);
}

export function cachedOrderItems(ids: number[], index: Map<number, Listing>) {
  const items: Listing[] = [];
  for (const id of ids) {
    const listing = cachedListing(index, id); // clean: service-query-in-loop
    if (listing) items.push(listing);
  }
  return items;
}

interface Order {
  id: number;
  total: number;
}

export class OrderWriter {
  private saveOrder(order: Order) {
    return database.transaction((manager) => manager.insert('orders', order));
  }

  async importOrders(orders: Order[]) {
    for (const order of orders) {
      await this.saveOrder(order); // expect: typeorm-transaction-in-loop
    }
  }

  async importBatch(orders: Order[]) {
    await database.transaction((manager) => manager.insert('orders', orders)); // clean: typeorm-transaction-in-loop
  }

  async submitOrder(order: Order) {
    await this.saveOrder(order); // clean: typeorm-transaction-in-loop
  }
}
