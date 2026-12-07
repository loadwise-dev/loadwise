// Request values used where the database client reads an object as query syntax: a Prisma `where`
// field and a mysql2 `?` placeholder.
import express from 'express';
import { PrismaClient } from '@prisma/client';
import { mysqlPool } from './db.js';

const prisma = new PrismaClient();
const app = express();

app.post('/password/reset', async (req, res) => {
  const user = await prisma.user.findFirst({ where: { resetToken: req.body.token } }); // expect: prisma-operator-injection
  res.json({ found: Boolean(user) });
});

app.post('/password/reset/strict', async (req, res) => {
  const user = await prisma.user.findFirst({ where: { resetToken: String(req.body.token) } }); // clean: prisma-operator-injection
  res.json({ found: Boolean(user) });
});

app.post('/session', async (req, res) => {
  const [rows] = await mysqlPool.query('SELECT id FROM users WHERE api_key = ?', [req.body.key]); // expect: mysql-object-placeholder-injection
  res.json({ found: rows.length > 0 });
});

app.post('/session/strict', async (req, res) => {
  const [rows] = await mysqlPool.query('SELECT id FROM users WHERE api_key = ?', [String(req.body.key)]); // clean: mysql-object-placeholder-injection
  res.json({ found: rows.length > 0 });
});

app.listen(3001);
