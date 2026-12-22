import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
export async function save(items: Item[]) {
  for (const item of items) {
    await prisma.user.create({ data: { name: item.name, active: true } });
  }
}