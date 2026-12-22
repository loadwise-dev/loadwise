import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
export async function read() {
  const where = { active: true };
  const total = (await prisma.user.findMany({ where })).length;
  const first = (await prisma.user.findMany({ where, orderBy: { id: 'asc' } }))[0];
  const firstId = (await prisma.user.findMany({ where }))[0]?.id;
  const loose = (await prisma.user.findMany({ where }))[0];
  return [total, first?.id, firstId, loose === undefined];
}