import { PrismaClient } from '@prisma/client';

const prisma = new PrismaClient();

export async function customersByOwner(storeId: number, adviserId: number) {
  await prisma.customer.findMany({ where: { adviserId } }); // expect: index-missing-filter
  await prisma.customer.findMany({ where: { storeId } }); // clean: index-missing-filter
}

export async function latestCustomers(storeId: number) {
  await prisma.customer.findFirst({ where: { storeId }, orderBy: { lastVisit: 'desc' } }); // expect: index-missing-order
  await prisma.customer.findFirst({ where: { storeId }, orderBy: { createdAt: 'desc' } }); // clean: index-missing-order
}

export async function searchCustomers(term: string) {
  await prisma.customer.findFirst({ where: { email: { equals: term, mode: 'insensitive' } } }); // expect: index-unusable-expression
  await prisma.customer.findFirst({ where: { email: term } }); // clean: index-unusable-expression

  await prisma.customer.findMany({ where: { email: { contains: term } } }); // expect: index-unusable-pattern
  await prisma.customer.findMany({ where: { name: { contains: term } } }); // clean: index-unusable-pattern
}
