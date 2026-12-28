import { PrismaClient } from '@prisma/client';
export interface Entry { action: string }
function toRow(entry: Entry) {
  return { action: entry.action };
}
function toRowAt(entry: Entry, index = 0) {
  return { action: entry.action + index };
}
export class AuditService {
  constructor(private prisma: PrismaClient) {}

  async log(client: PrismaClient, entry: Entry): Promise<void> {
    await client.log.create({ data: toRow(entry) });
  }
  async logMany(client: PrismaClient, entries: Entry[]): Promise<void> {
    if (!entries.length) return;
    await client.log.createMany({ data: entries.map((entry) => toRow(entry)) });
  }
}
