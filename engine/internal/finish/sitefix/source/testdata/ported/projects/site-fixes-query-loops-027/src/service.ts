import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
export async function save(items: Item[]) {
  for (const item of items) {
    await prisma.user.create({ data: { name: item.name, team: { connect: { id: 1 } } } });
  }
  for (const item of items) {
    const created = await prisma.user.create({ data: { name: item.name } });
    console.log(created);
  }
  for (const item of items) {
    console.log(item);
    await prisma.user.create({ data: { name: item.name } });
  }
  const results = await Promise.all(items.map((item) => prisma.user.create({ data: { name: item.name } })));
  return results;
}