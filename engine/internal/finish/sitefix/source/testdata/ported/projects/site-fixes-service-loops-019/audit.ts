import { PrismaClient } from '@prisma/client';
export interface Entry { action: string }
export class AuditService {
  constructor(private prisma: PrismaClient) {}

  async log(entry: Entry): Promise<void> {
    await this.prisma.log.create({ data: { action: entry.action } });
  }
}
