import { PrismaClient } from '@prisma/client';

const prisma = new PrismaClient();

export async function creditBalance(userId: number, amount: number) {
  const user = await prisma.user.findUniqueOrThrow({ where: { id: userId } });
  return prisma.user.update({
    where: { id: userId },
    data: { balance: user.balance + amount },
  });
}

export async function debitBalance(userId: number) {
  const user = await prisma.user.findUniqueOrThrow({ where: { id: userId } });
  return prisma.user.update({
    where: { id: userId },
    data: { balance: user.balance - 5 },
  });
}

export async function createUserWithPost(email: string, title: string) {
  const user = await prisma.user.create({ data: { email, balance: 0 } });
  const post = await prisma.post.create({ data: { title, published: true, authorId: user.id } });
  return { user, post };
}

export async function listDistinctEmails() {
  return prisma.user.findMany({
    distinct: ['email'],
    select: { email: true },
  });
}

export async function listDistinctEmailsPaged() {
  return prisma.user.findMany({
    distinct: ['email'],
    select: { email: true },
    take: 10,
  });
}

export async function listUsersWithCounts(take: number) {
  return prisma.user.findMany({
    take,
    select: {
      id: true,
      _count: {
        select: {
          posts: true,
          comments: true,
        },
      },
    },
  });
}

export async function listUsersWithCountsBatch(take: number) {
  const [users, total] = await prisma.$transaction([
    prisma.user.findMany({
      take,
      include: {
        _count: {
          select: {
            posts: { where: { published: true } },
          },
        },
      },
    }),
    prisma.user.count(),
  ]);
  return { users, total };
}
