import type { PrismaClient } from '@prisma/client';
async function run(db: PrismaClient, ids: number[]) {
  await db.user.findMany({ where: { id: { in: ids } /* active only */ }, select: { tenantId: true }, distinct: ['tenantId'] });
  await db.user.findMany({ select: { tenantId: true /* the tenant */ }, distinct: ['tenantId'] });
  await db.user.findMany({
    // Tenants with at least one user.
    select: { tenantId: true },
    distinct: ['tenantId'],
  });
}
