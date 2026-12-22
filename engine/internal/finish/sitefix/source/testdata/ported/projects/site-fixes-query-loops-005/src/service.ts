import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
export async function load(items: Item[]) {
  const names = [];
  for (const item of items) {
    const user = await prisma.user.findUnique({ where: { id: item.userId } });
    names.push(user?.id);
  }
  return names;
}