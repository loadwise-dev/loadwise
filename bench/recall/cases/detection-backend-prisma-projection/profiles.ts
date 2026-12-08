// Profile API on Prisma. Positives load Json or Bytes columns to read a few scalar fields; negatives select or use them.
import express from 'express';
import { PrismaClient } from '@prisma/client';

const prisma = new PrismaClient();
const app = express();

app.get('/users/:id/name', async (req, res) => {
  const user = await prisma.user.findUnique({ where: { id: Number(req.params.id) } }); // expect: prisma-wide-projection
  if (!user) return res.sendStatus(404);
  res.send(user.name);
});

app.get('/assets/:id/label', async (req, res) => {
  const asset = await prisma.asset.findFirst({ where: { id: Number(req.params.id) } }); // expect: prisma-wide-projection
  res.send(asset?.name ?? '');
});

app.get('/users/:id/summary', async (req, res) => {
  const user = await prisma.user.findUnique({ where: { id: Number(req.params.id) }, select: { name: true } }); // clean: prisma-wide-projection
  res.send(user?.name ?? '');
});

app.get('/users/:id/profile', async (req, res) => {
  const user = await prisma.user.findUnique({ where: { id: Number(req.params.id) } }); // clean: prisma-wide-projection
  res.json({ name: user?.name, profile: user?.profile });
});
