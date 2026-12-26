import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
export async function save(items: Item[]) {
  await Promise.all(items.map((item) => prisma.user.create({ data: { name: item.name } })));
}