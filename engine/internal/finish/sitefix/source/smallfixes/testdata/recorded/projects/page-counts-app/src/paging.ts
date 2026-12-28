import { Repository } from 'typeorm';
import type { PrismaClient } from '@prisma/client';

interface User { id: number; active: boolean; }

// TypeORM repository adjacent pair (fixable)
export async function listUsersRepo(repo: Repository<User>, skip: number, take: number) {
  // café non-ASCII prefix
  const total = await repo.count({ where: { active: true } });
  const rows = await repo.find({ where: { active: true }, skip, take });
  return { total, rows };
}

// TypeORM query builder adjacent pair (fixable)
export async function listUsersQb(repo: Repository<User>, skip: number, take: number) {
  const qb = repo.createQueryBuilder('u').where('u.active = :active', { active: true });
  const total = await qb.getCount();
  const rows = await qb.skip(skip).take(take).getMany();
  return { total, rows };
}

// TypeORM query builder with harmless statement between (fixable, mergeIntoRows)
export async function listUsersQbBetween(repo: Repository<User>, page: number, size: number) {
  const qb = repo.createQueryBuilder('u').where('u.active = :active', { active: true });
  const total = await qb.getCount();
  const skip = (page - 1) * size;
  const rows = await qb.skip(skip).take(size).getMany();
  return { total, rows };
}

// TypeORM repository with comment between (decline)
export async function listUsersComment(repo: Repository<User>, skip: number, take: number) {
  const total = await repo.count({ where: { active: true } });
  // keep separate
  const rows = await repo.find({ where: { active: true }, skip, take });
  return { total, rows };
}

// TypeORM repository with typed annotation (decline)
export async function listUsersTyped(repo: Repository<User>, skip: number, take: number) {
  const total: number = await repo.count({ where: { active: true } });
  const rows = await repo.find({ where: { active: true }, skip, take });
  return { total, rows };
}

// Prisma adjacent pair one-line (fixable)
export async function listUsersPrisma(prisma: PrismaClient, skip: number, take: number) {
  const total = await prisma.user.count({ where: { active: true } });
  const rows = await prisma.user.findMany({ where: { active: true }, skip, take });
  return { total, rows };
}

// Prisma adjacent pair multiline (> 100 chars)
export async function listUsersPrismaLong(prisma: PrismaClient, skip: number, take: number, organizationId: string) {
  const total = await prisma.user.count({ where: { active: true, organizationId } });
  const rows = await prisma.user.findMany({ where: { active: true, organizationId }, skip, take });
  return { total, rows };
}
