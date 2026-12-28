import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
export async function load(items: Item[]) {
  let previous = 0;
  for (const item of items) {
    const user = await prisma.user.findUnique({ where: { id: previous } });
    previous = item.userId + (user?.id ?? 0);
  }
  for (const item of items) {
    await prisma.user.update({ where: { id: item.userId }, data: { active: true } });
    const user = await prisma.user.findUnique({ where: { id: item.userId } });
    console.log(user);
  }
  for (const item of items) {
    try {
      console.log(await prisma.user.findUnique({ where: { id: item.userId } }));
    } catch {}
  }
}