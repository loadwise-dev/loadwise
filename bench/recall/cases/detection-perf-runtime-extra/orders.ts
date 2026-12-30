import type { Document, Model } from 'mongoose';

interface Order extends Document {
  status: string;
}
declare const orders: Model<Order>;

export async function orderSnapshot(id: string) {
  const order = await orders.findById(id); // expect: mongoose-hydrate-for-to-object
  if (!order) return null;
  return order.toObject();
}

export async function shipOrder(id: string) {
  const order = await orders.findById(id); // clean: mongoose-hydrate-for-to-object
  if (!order) return null;
  order.status = 'shipped';
  await order.save();
  return order.toObject();
}

export async function recentOrders(status: string) {
  return await orders.find({ status }).limit(20); // expect: mongoose-missing-lean
}

export async function recentOrderData(status: string) {
  return await orders.find({ status }).limit(20).lean(); // clean: mongoose-missing-lean
}

export async function countOrders(status: string) {
  return (await orders.find({ status }).lean()).length; // expect: orm-count-materialization
}

export async function pageSize(status: string) {
  return (await orders.find({ status }).limit(20).lean()).length; // clean: orm-count-materialization
}
