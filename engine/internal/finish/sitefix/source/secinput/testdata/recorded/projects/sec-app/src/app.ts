import bcrypt from 'bcrypt';
import { createCipheriv } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import express from 'express';
import mysql from 'mysql2/promise';
import { PrismaClient } from '@prisma/client';

const app = express();
const prisma = new PrismaClient();

app.get('/redirect', (req, res) => {
  const next = String(req.query.next);
  res.redirect(next);
});

app.get('/file', (req, res) => {
  const name = String(req.query.name);
  const data = fs.readFileSync(path.join('/var/uploads', name), 'utf8');
  res.send(data);
});

app.get('/search', (req, res) => {
  const q = String(req.query.q);
  const re = new RegExp(q);
  res.json({ ok: re.test('hello') });
});

export async function queryUser(conn: mysql.Connection, email: string) {
  return conn.query(`SELECT * FROM users WHERE email = '${email}'`);
}

export async function rawPrisma(id: number) {
  return prisma.$queryRawUnsafe(`SELECT * FROM users WHERE id = ${id}`);
}

export async function weakHash(pw: string) {
  return bcrypt.hash(pw, 6);
}

export function weakTls() {
  return { rejectUnauthorized: false };
}

export function weakOtp() {
  return Math.floor(Math.random() * 1000000);
}

export function weakCipher(key: Buffer, iv: Buffer) {
  return createCipheriv('aes-256-cbc', key, iv);
}

export { app };
