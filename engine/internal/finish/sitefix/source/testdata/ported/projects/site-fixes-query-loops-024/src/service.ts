import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
export async function load(ids: number[], seen: unknown[]) {
  for (const id of ids) {
    seen.push(await prisma.user.findUnique({ where: { id }, select: { id: true } }));
  }
}