// Account API on query builders and drivers. Positives write the whole request body; negatives pick fields.
import express from 'express';
import { drizzle } from 'drizzle-orm/node-postgres';
import knex from 'knex';
import { MongoClient } from 'mongodb';
import * as mysql from 'mysql2/promise';
import { Pool } from 'pg';
import { accounts } from './schema.js';

const db = drizzle(new Pool());
const sqlBuilder = knex({ client: 'pg' });
const profiles = new MongoClient('mongodb://localhost:27017').db('app').collection('profiles');
const pool = mysql.createPool({ uri: 'mysql://localhost/app' });
const app = express();
app.use(express.json());

app.post('/accounts', async (req, res) => {
  await db.insert(accounts).values(req.body); // expect: mass-assignment
  res.sendStatus(201);
});

app.post('/accounts/named', async (req, res) => {
  await db.insert(accounts).values({ name: req.body.name, email: req.body.email }); // clean: mass-assignment
  res.sendStatus(201);
});

app.put('/members/:id', async (req, res) => {
  await sqlBuilder('members').where({ id: req.params.id }).update(req.body); // expect: mass-assignment
  res.sendStatus(204);
});

app.put('/members/:id/name', async (req, res) => {
  await sqlBuilder('members').where({ id: req.params.id }).update({ name: req.body.name }); // clean: mass-assignment
  res.sendStatus(204);
});

app.put('/profiles/:id', async (req, res) => {
  await profiles.updateOne({ _id: req.params.id }, { $set: req.body }); // expect: mass-assignment
  res.sendStatus(204);
});

app.put('/profiles/:id/bio', async (req, res) => {
  await profiles.updateOne({ _id: req.params.id }, { $set: { bio: String(req.body.bio) } }); // clean: mass-assignment
  res.sendStatus(204);
});

app.post('/orders', async (req, res) => {
  await pool.query('INSERT INTO orders SET ?', [req.body]); // expect: mass-assignment
  res.sendStatus(201);
});

app.post('/orders/quick', async (req, res) => {
  await pool.query('INSERT INTO orders (sku, quantity) VALUES (?, ?)', [req.body.sku, req.body.quantity]); // clean: mass-assignment
  res.sendStatus(201);
});

app.listen(3000);
