import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
export async function load(items: Item[]) {
  for (const item of items) console.log(await prisma.user.findMany({ where: { id: item.userId }, take: 5 }));
  for (const item of items) console.log(await prisma.user.findMany({ where: { id: item.userId }, distinct: ['score'] }));
  for (const item of items) console.log(await prisma.user.findMany({ where: { profile: { id: item.userId } } }));
  for (const item of items) {
    try {
      console.log(await prisma.user.findMany({ where: { id: item.userId } }));
    } catch {}
  }
}