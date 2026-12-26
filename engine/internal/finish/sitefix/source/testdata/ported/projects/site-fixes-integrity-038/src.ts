import { PrismaClient } from '@prisma/client';
import { requireTenantId as currentTenant } from '@app/auth';
const db = new PrismaClient();
export function list(input: string) {
  const tenantId = currentTenant();
  { db.invoice.findMany({}); }
  { const tenantId = String(input); db.invoice.findMany({}); }
  { db.invoice.findMany({}); const tenantId = currentTenant(); }
  for (const tenantId of [input]) { db.invoice.findMany({}); }
}