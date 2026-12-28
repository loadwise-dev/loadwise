import { PrismaClient } from '@prisma/client';
import { Pool } from 'pg';
import type { Request, Response } from 'express';

const prisma = new PrismaClient();
const pool = new Pool();

export async function pingDb() {
  const client = await pool.connect();
  return client.query('SELECT 1');
}

export async function queryPerRequest(id: string) {
  const localPool = new Pool();
  const result = await localPool.query('SELECT * FROM users WHERE id = $1', [id]);
  await localPool.end();
  return result.rows;
}

export async function escapedTx(email: string) {
  return prisma.$transaction(async (tx) => {
    const user = await tx.user.create({ data: { email } });
    await prisma.auditLog.create({ data: { userId: user.id } });
    return user;
  });
}

export function handleBody(req: Request, res: Response) {
  const payload = JSON.parse(req.body.raw);
  res.json(payload);
}

export async function loadIfAllowed(userId: string, allowed: boolean) {
  const user = await prisma.user.findUnique({ where: { id: userId } });
  if (!allowed) {
    return null;
  }
  return user;
}
