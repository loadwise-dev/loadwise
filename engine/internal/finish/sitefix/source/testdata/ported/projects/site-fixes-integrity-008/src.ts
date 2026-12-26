import { PrismaClient } from '@prisma/client';
import { requireTenantId } from '@app/auth';
const db = new PrismaClient();
export async function list(input: { id: number; tenant: string }, filter: object) {
  const tenantId = requireTenantId();
  db.invoice.findMany({ where: { paid: true } });
  db.invoice.findMany({ select: { id: true } });
  db.invoice.findUnique({
    where: {
      id: input.id,
    },
  });
  db.invoice.findMany({ where: filter });
  db.invoice.findMany({ where: { tenantId: input.tenant } });
}