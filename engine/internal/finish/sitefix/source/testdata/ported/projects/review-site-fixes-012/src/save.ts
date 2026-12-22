import type { PrismaClient } from '@prisma/client';
declare const prisma: PrismaClient;
export async function save(items: { name: string }[]) {
  for (const item of items) {
    // legacy rows keep their own ids
    await prisma.user.create({ data: { name: item.name } });
  }
}
