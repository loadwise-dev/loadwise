// Counters on the MongoDB driver and ioredis. Positives compute the new value in JavaScript;
// negatives use the server's atomic operators or WATCH.
import Redis from 'ioredis';
import type { Db } from 'mongodb';

interface Product {
  _id: string;
  stock: number;
}

declare const mongo: Db;
const products = mongo.collection<Product>('products');
const redis = new Redis();

export async function reserve(id: string, quantity: number) {
  const product = await products.findOne({ _id: id });
  await products.updateOne({ _id: id }, { $set: { stock: product.stock - quantity } }); // expect: check-then-update-race
}

export async function reserveAtomic(id: string, quantity: number) {
  await products.updateOne({ _id: id, stock: { $gte: quantity } }, { $inc: { stock: -quantity } }); // clean: check-then-update-race
}

export async function addPoints(userId: string, points: number) {
  const key = `points:${userId}`;
  const current = await redis.get(key);
  await redis.set(key, Number(current ?? 0) + points); // expect: check-then-update-race
}

export async function addPointsAtomic(userId: string, points: number) {
  await redis.incrby(`points:${userId}`, points); // clean: check-then-update-race
}

export async function addPointsWatched(userId: string, points: number) {
  const key = `points:${userId}`;
  await redis.watch(key);
  const current = await redis.get(key);
  await redis // clean: check-then-update-race
    .multi()
    .set(key, Number(current ?? 0) + points)
    .exec();
}
