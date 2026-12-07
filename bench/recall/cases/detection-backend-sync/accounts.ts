// Account service. Positives block the event loop inside async request work; negatives run at
// module load, use the async API or call cheap synchronous helpers.
import crypto from 'node:crypto';
import fs from 'node:fs';
import express from 'express';
import bcrypt from 'bcrypt';
import * as argon2 from '@node-rs/argon2';

const app = express();
const config = JSON.parse(fs.readFileSync('config.json', 'utf8')); // clean: node-sync-fs-in-async
const salt = config.salt as string;

app.get('/terms', async (_req, res) => {
  const terms = fs.readFileSync('terms.html', 'utf8'); // expect: node-sync-fs-in-async
  res.send(terms);
});

app.get('/privacy', async (_req, res) => {
  const privacy = await fs.promises.readFile('privacy.html', 'utf8'); // clean: node-sync-fs-in-async
  res.send(privacy);
});

app.post('/api-keys', async (req, res) => {
  const derived = crypto.pbkdf2Sync(req.body.secret, salt, 100_000, 64, 'sha512'); // expect: node-sync-crypto-in-async
  res.json({ key: derived.toString('hex') });
});

export async function deriveSessionKey(token: string) {
  return crypto.scryptSync(token, salt, 64); // expect: node-sync-crypto-in-async
}

app.post('/etag', async (req, res) => {
  const etag = crypto.createHash('sha256').update(JSON.stringify(req.body)).digest('hex'); // clean: node-sync-crypto-in-async
  res.json({ etag, requestId: crypto.randomUUID() }); // clean: node-sync-crypto-in-async
});

app.post('/signup', async (req, res) => {
  const passwordHash = bcrypt.hashSync(req.body.password, 12); // expect: password-hash-sync-in-async
  res.json({ passwordHash });
});

app.post('/signup-async', async (req, res) => {
  const passwordHash = await bcrypt.hash(req.body.password, 12); // clean: password-hash-sync-in-async
  res.json({ passwordHash });
});

app.post('/signup-argon2', async (req, res) => {
  const passwordHash = argon2.hashSync(req.body.password); // expect: password-hash-sync-in-async
  res.json({ passwordHash });
});

app.post('/signup-argon2-async', async (req, res) => {
  const passwordHash = await argon2.hash(req.body.password); // clean: password-hash-sync-in-async
  res.json({ passwordHash });
});
