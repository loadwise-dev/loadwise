import { PrismaClient } from '@prisma/client';
declare const prisma: PrismaClient;
export async function findEntry(id: number) {
  return prisma.entry.findUnique({ where: { id } });
}
