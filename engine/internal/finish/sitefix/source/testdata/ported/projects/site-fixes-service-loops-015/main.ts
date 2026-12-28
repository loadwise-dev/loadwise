import { PrismaClient } from '@prisma/client';
import { AuditService, Entry } from './audit.js';
export class Worker {
  constructor(private audit: AuditService, private prisma: PrismaClient) {}
  async other(entries: Entry[]) {
    for (const entry of entries) {
      await this.audit.log(this.prisma, entry);
    }
  }
  async record(entries: Entry[]) {
    for (const entry of entries) {
      await this.audit.log(this.prisma, entry);
    }
  }
}
