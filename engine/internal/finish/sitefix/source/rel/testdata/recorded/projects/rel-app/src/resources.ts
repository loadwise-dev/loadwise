import express from 'express';
import { open } from 'node:fs/promises';
import { Pool } from 'pg';
import { chromium } from 'playwright';
import { DataSource } from 'typeorm';

const app = express();
const pool = new Pool({ host: 'localhost' });

app.post('/items', (req, res) => {
  const name = req.body.name.trim();
  res.json({ name });
});

export async function readConfig(path: string) {
  const handle = await open(path, 'r');
  const data = await handle.readFile('utf8');
  return data;
}

export async function runQuery(dataSource: DataSource) {
  const runner = dataSource.createQueryRunner();
  await runner.connect();
  const result = await runner.query('SELECT 1');
  await runner.release();
  return result;
}

export async function scrape(url: string) {
  const browser = await chromium.launch();
  const page = await browser.newPage();
  await page.goto(url);
  return await page.title();
}

export { app, pool };
