// Greeting API on Prisma. The positive guards the row with && before reading a scalar field; the negative
// reads the Json column through a destructured row.
import express from 'express';
import { PrismaClient } from '@prisma/client';

const prisma = new PrismaClient();
const app = express();

app.get('/users/:id/greeting', async (req, res) => {
  const user = await prisma.user.findUnique({ where: { id: Number(req.params.id) } }); // expect: prisma-wide-projection
  res.send(user && user.name);
});

app.get('/users/profiles', async (_req, res) => {
  const users = await prisma.user.findMany({ take: 20 }); // clean: prisma-wide-projection
  const lines: string[] = [];
  for (const { name, profile } of users) lines.push(name + JSON.stringify(profile));
  res.send(lines.join('\n'));
});
