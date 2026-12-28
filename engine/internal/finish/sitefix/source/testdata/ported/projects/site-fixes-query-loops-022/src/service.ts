import type { PrismaClient } from '@prisma/client';
type Item = { userId: number, name: string };
declare const prisma: PrismaClient;
export async function read() {
  const inactive = (await prisma.user.findMany({ select: { active: true } })).filter((row) => row.active === false);
  const scoped = (await prisma.user.findMany({ where: { score: 1 } })).filter((row) => row.id === 7);
  const top = (await prisma.user.findMany()).sort((a, b) => b.score - a.score).slice(0, 3);
  const ordered = (await prisma.user.findMany({ orderBy: { id: 'asc' } })).sort((a, b) => a.score - b.score).slice(0, 2);
  return [inactive, scoped, top, ordered];
}