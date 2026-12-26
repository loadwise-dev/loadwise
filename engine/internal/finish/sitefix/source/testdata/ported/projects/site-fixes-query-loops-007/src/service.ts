import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
declare const tx: PrismaClient;
export async function rename(items: Item[]) {
  await Promise.all(items.map((item) => prisma.user.update({ where: { id: item.userId }, data: { name: item.name } })));
  await Promise.all(items.map((item) => tx.user.update({ where: { id: item.userId }, data: { name: item.name } })));
  for (const [index, item] of items.entries()) {
    await prisma.user.create({
      data: {
        name: item.name,
        position: index,
        team: { connect: { id: 1 } },
        profile: { create: { bio: item.name } },
        active: true,
      },
    });
  }
}