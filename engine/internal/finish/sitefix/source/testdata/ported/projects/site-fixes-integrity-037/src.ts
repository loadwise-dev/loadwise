import { PrismaClient } from '@prisma/client';
class Warehouse {
  constructor(readonly db: PrismaClient) {}
  save() {
    return this.db.$transaction(async () => {
      await this.db.stock.update({});
    });
  }
}