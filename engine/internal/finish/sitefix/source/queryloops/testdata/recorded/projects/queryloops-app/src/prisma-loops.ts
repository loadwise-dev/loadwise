import { PrismaClient } from '@prisma/client';

const prisma = new PrismaClient();

export async function loadUsers(ids: string[]) {
  const users = [];
  for (const id of ids) {
    const user = await prisma.user.findUnique({ where: { id } });
    if (user) users.push(user);
  }
  return users;
}

export async function countPosts(userIds: string[]) {
  const counts: number[] = [];
  for (const userId of userIds) {
    const count = await prisma.post.count({ where: { userId } });
    counts.push(count);
  }
  return counts;
}

export async function createUsers(names: string[]) {
  for (const name of names) {
    await prisma.user.create({ data: { name } });
  }
}

export async function countAllUsers() {
  return (await prisma.user.findMany()).length;
}

export async function firstUser() {
  return (await prisma.user.findMany())[0].name;
}

export async function activeUsers() {
  return (await prisma.user.findMany()).filter((u) => u.active === true);
}
