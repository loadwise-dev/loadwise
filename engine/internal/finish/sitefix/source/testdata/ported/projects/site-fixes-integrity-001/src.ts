import { PrismaClient } from '@prisma/client';
const db = new PrismaClient();
export async function list(tenantId: string) {
  return db.invoice.findMany({ where: { paid: true } });
}