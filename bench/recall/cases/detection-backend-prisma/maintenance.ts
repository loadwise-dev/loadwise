// Invoice maintenance on Prisma. Positives write every row; negatives keep the filter.
import express from 'express';
import { PrismaClient } from '@prisma/client';

const prisma = new PrismaClient();
const app = express();

app.post('/invoices/:customerId/archive', async (req, res) => {
  const customerId = Number(req.params.customerId);
  await prisma.invoice.updateMany({ data: { archived: true } }); // expect: orm-unfiltered-write
  await prisma.invoice.updateMany({ where: { customerId }, data: { archived: true } }); // clean: orm-unfiltered-write
  res.sendStatus(204);
});

app.delete('/invoices/:customerId/drafts', async (req, res) => {
  const customerId = Number(req.params.customerId);
  await prisma.invoice.deleteMany({}); // expect: orm-unfiltered-write
  await prisma.invoice.deleteMany({ where: { customerId, status: 'draft' } }); // clean: orm-unfiltered-write
  res.sendStatus(204);
});
