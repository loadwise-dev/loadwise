import { PrismaClient } from '@prisma/client';

const prisma = new PrismaClient();

export async function openAccount(balance: number): Promise<void> {
  const account = await prisma.account.create({ data: { balance } });
  await prisma.entry.create({ data: { accountId: account.id, amount: balance } }); // expect: prisma-dependent-writes
}

export async function openAccountAtomically(balance: number): Promise<void> {
  await prisma.$transaction(async (transaction) => {
    const account = await transaction.account.create({ data: { balance } });
    await transaction.entry.create({ data: { accountId: account.id, amount: balance } }); // clean: prisma-dependent-writes
  });
}

export async function deposit(id: number, amount: number): Promise<void> {
  const account = await prisma.account.findUniqueOrThrow({ where: { id } });
  await prisma.account.update({ where: { id }, data: { balance: account.balance + amount } }); // expect: prisma-read-modify-write
}

export async function depositAtomically(id: number, amount: number): Promise<void> {
  await prisma.account.update({ where: { id }, data: { balance: { increment: amount } } }); // clean: prisma-read-modify-write
}

export async function recordDeposit(id: number, amount: number): Promise<void> {
  await prisma.$transaction(async (transaction) => {
    await transaction.account.update({ where: { id }, data: { balance: { increment: amount } } });
    await prisma.entry.create({ data: { accountId: id, amount } }); // expect: prisma-transaction-client-escape
  });
}

export async function recordDepositAtomically(id: number, amount: number): Promise<void> {
  await prisma.$transaction(async (transaction) => {
    await transaction.account.update({ where: { id }, data: { balance: { increment: amount } } });
    await transaction.entry.create({ data: { accountId: id, amount } }); // clean: prisma-transaction-client-escape
  });
}
