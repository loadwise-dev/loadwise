import { PrismaClient } from '@prisma/client';
import { requireTenantId } from '@app/auth';
const db = new PrismaClient();
export async function list(input: { id: number; tenant: string }, filter: object) {
  const tenantId = requireTenantId();
  db.invoice.findMany({ where: { tenantId, paid: true } });
  db.invoice.findMany({ where: { tenantId }, select: { id: true } });
  db.invoice.findUnique({
    where: {
      tenantId,
      id: input.id,
    },
  });
  db.invoice.findMany({ where: { AND: [filter, { tenantId }] } });
  db.invoice.findMany({ where: { tenantId: input.tenant } });
}