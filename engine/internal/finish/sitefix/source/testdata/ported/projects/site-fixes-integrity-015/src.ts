import { PrismaClient } from '@prisma/client';
export async function run(db: PrismaClient, other: PrismaClient) {
  return db.$transaction(async (tx) => {
    { const tx = other; await db.stock.create({}); }
  });
}