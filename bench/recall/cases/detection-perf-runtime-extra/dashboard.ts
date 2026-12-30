import { readOrders, readOwnerId } from '@store/reads';

export async function accountDashboard(accountId: string) {
  const ownerId = await readOwnerId(accountId);
  const orders = await readOrders(accountId); // expect: known-reads-awaited-serially
  return { ownerId, orders };
}

export async function ownerDashboard(accountId: string) {
  const ownerId = await readOwnerId(accountId);
  const orders = await readOrders(ownerId); // clean: known-reads-awaited-serially
  return { ownerId, orders };
}

export function collectIds(orders: { id: string }[]) {
  let ids: string[] = [];
  for (const order of orders) {
    ids = [...ids, order.id]; // expect: loop-copy-accumulator
  }
  return ids;
}

export function appendIds(orders: { id: string }[]) {
  const ids: string[] = [];
  for (const order of orders) {
    ids.push(order.id); // clean: loop-copy-accumulator
  }
  return ids;
}

export function cheapestPrice(prices: number[]) {
  return [...prices].sort((left, right) => left - right)[0]; // expect: numeric-sort-for-extreme
}

export function rankedPrices(prices: number[]) {
  return [...prices].sort((left, right) => left - right); // clean: numeric-sort-for-extreme
}
