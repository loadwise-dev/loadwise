import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
export async function stats(byDay: Map<string, { total: number }>, storeId: number) {
  for (const [day, totals] of byDay) {
    await prisma.user.create({ data: { storeId, day, ...totals } });
  }
}