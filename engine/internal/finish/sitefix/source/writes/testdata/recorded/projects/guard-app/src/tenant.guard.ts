import { PrismaClient } from '@prisma/client';

export class TenantGuard {
  constructor(private readonly prisma: PrismaClient) {}

  async canActivate(slug: string) {
    const tenant = await this.prisma.tenant.findUnique({ where: { slug } });
    return Boolean(tenant);
  }
}
