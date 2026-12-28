import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
const STATUSES = ['new', 'paid'];
export async function seed(storeIndex: number) {
  for (const [statusIndex, status] of STATUSES.entries()) {
    const key = `order-${storeIndex}-${statusIndex}`;
    const existing = await prisma.user.findUnique({ where: { key } });
    if (existing) continue;
    await prisma.user.create({ data: { key, status } });
  }
}