import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
export async function totals(items: Item[]) {
  for (const item of items) {
    const stats = await prisma.user.aggregate({ where: { id: item.userId }, _avg: { score: true }, _count: { _all: true } });
    console.log(stats._count._all, stats._avg.score);
  }
  for (const item of items) {
    if ((await prisma.user.count({ where: { id: item.userId, active: true } })) === 0) console.log(item);
  }
}