import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
declare const SEED_ITEMS: Item[];
export async function sync(items: Item[]) {
  for (const item of SEED_ITEMS) {
    const user = await prisma.user.findUnique({ where: { id: item.userId } });
    await prisma.user.update({ where: { id: item.userId }, data: { active: !user } });
  }
  for (const item of items) {
    const user = await prisma.user.findUnique({ where: { id: item.userId } });
    await prisma.user.update({ where: { id: item.userId }, data: { active: !user } });
  }
}