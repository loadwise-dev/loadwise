// Account API on Hono: lists users and reports failures.
import { Hono } from 'hono';
import { PrismaClient } from '@prisma/client';

const prisma = new PrismaClient();
const app = new Hono();

app.get('/users', async (c) => {
  try {
    return c.json(await prisma.user.findMany());
  } catch (err) {
    return c.json({ error: err.message }, 500); // expect: database-error-in-response
  }
});

app.get('/users/search', async (c) => {
  try {
    return c.json(await prisma.user.findMany({ take: 10 }));
  } catch (err) {
    return c.json({ error: err.message }, 400); // clean: database-error-in-response
  }
});

app.onError((err, c) => c.text(err.stack, 500)); // expect: error-stack-in-response

export default app;
