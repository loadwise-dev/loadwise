// Wallet balances on TypeORM and Knex. Positives write back a value computed from an unlocked read;
// negatives lock the row or let the database do the arithmetic.
import knex from 'knex';
import { Repository } from 'typeorm';

export class Wallet {
  id: string;
  balance: number;
}

declare const wallets: Repository<Wallet>;
const db = knex({ client: 'pg' });

export async function withdraw(id: string, amount: number) {
  const wallet = await wallets.findOneBy({ id });
  wallet.balance -= amount;
  await wallets.save(wallet); // expect: check-then-update-race
}

export async function withdrawLocked(id: string, amount: number) {
  const wallet = await wallets.findOne({ where: { id }, lock: { mode: 'pessimistic_write' } });
  wallet.balance -= amount;
  await wallets.save(wallet); // clean: check-then-update-race
}

export async function deposit(id: string, amount: number) {
  await wallets.increment({ id }, 'balance', amount); // clean: check-then-update-race
}

export async function charge(id: string, amount: number) {
  const row = await db('wallets').where({ id }).first();
  const wallet = db('wallets').where({ id });
  await wallet.update({ balance: row.balance - amount }); // expect: check-then-update-race
}

export async function chargeLocked(id: string, amount: number) {
  const row = await db('wallets').where({ id }).forUpdate().first();
  const wallet = db('wallets').where({ id });
  await wallet.update({ balance: row.balance - amount }); // clean: check-then-update-race
}
