import { PrismaClient } from '@prisma/client';
export async function run(db: PrismaClient) {
  return db.$transaction(async (tx) => {
    await db.stock.create({});
    await tx.stock.update({});
  });
}