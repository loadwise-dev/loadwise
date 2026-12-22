import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
export async function load(items: Item[]) {
  for (const item of items) {
    if (!item.userId) continue;
    const user = await prisma.user.findUnique({ where: { id: item.userId, active: true }, select: { score: true } });
    console.log(user);
  }
}