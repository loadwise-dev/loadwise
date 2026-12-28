import { PrismaClient } from '@prisma/client';
import Redis from 'ioredis';
import { Queue } from 'bullmq';
import axios from 'axios';
import axiosRetry from 'axios-retry';

const prisma = new PrismaClient();
const redis = new Redis();
const emailQueue = new Queue('email');

axiosRetry(axios, { retries: 3 });

export async function findActiveOrders(status: string) {
  return prisma.order.findMany({
    where: { userId: 1 },
    orderBy: { createdAt: 'desc' },
  });
}

export async function bumpCounter(key: string) {
  await redis.incr(key);
  await redis.expire(key, 60);
}

export async function bumpCounterAssigned(key: string) {
  const count = await redis.incr(key);
  await redis.expire(key, 60);
  return count;
}

export async function getAllKeys(prefix: string) {
  const keys = await redis.keys(`${prefix}:*`);
  return keys;
}

export async function retryFetch(url: string) {
  for (let attempt = 0; attempt < 3; attempt++) {
    try {
      return await fetch(url);
    } catch (err) {
      console.error('retry failed', err);
    }
  }
}

export async function enqueueAll(userIds: string[]) {
  for (const userId of userIds) {
    await emailQueue.add('welcome', { userId });
  }
}

export async function createWithNotification(email: string, status: string) {
  return prisma.$transaction(async (tx) => {
    await fetch('https://example.com/notify');
    return tx.user.create({ data: { email, status } });
  });
}
