import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
export async function save(items: Item[]) {
  await prisma.$transaction(async (prismaTx: PrismaClient) => {
    for (const item of items) {
      await prismaTx.user.update({ where: { id: item.userId }, data: { name: item.name } });
    }
  });
}