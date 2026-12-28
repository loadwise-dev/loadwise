import { PrismaClient } from '@prisma/client';

const prisma = new PrismaClient();

export async function loadDashboard(userId: string) {
  const user = await prisma.user.findUnique({ where: { id: userId } });
  const orders = await prisma.order.findMany({ where: { userId } });
  return { user, orders };
}
