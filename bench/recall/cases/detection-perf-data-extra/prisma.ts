// Full reads and aggregate work on the parcel dashboard, with page and key boundaries as controls.
import { PrismaClient } from '@prisma/client';

const prisma = new PrismaClient();

export async function hasWaiting() {
  return (await prisma.parcel.count({ where: { status: 'waiting' } })) > 0; // expect: prisma-count-for-existence
}

export async function exceedsCapacity() {
  return (await prisma.parcel.count({ where: { status: 'waiting' } })) > 50; // clean: prisma-count-for-existence
}

export async function totalByStatus(status: string) {
  return (await prisma.parcel.findMany({ where: { status } })).length; // expect: prisma-count-materialization
}

export async function pageSize(status: string) {
  return (await prisma.parcel.findMany({ where: { status }, take: 20 })).length; // clean: prisma-count-materialization
}

export function carriers() {
  return prisma.parcel.findMany({ distinct: ['carrier'], select: { carrier: true } }); // expect: prisma-distinct-in-memory
}

export function uniqueParcels() {
  return prisma.parcel.findMany({ distinct: ['carrier', 'id'] }); // clean: prisma-distinct-in-memory
}

export async function waiting() {
  return (await prisma.parcel.findMany()).filter((parcel) => parcel.status === 'waiting'); // expect: prisma-filter-materialization
}

export async function waitingOnPage() {
  return (await prisma.parcel.findMany({ take: 20 })).filter((parcel) => parcel.status === 'waiting'); // clean: prisma-filter-materialization
}

export async function latest() {
  return (await prisma.parcel.findMany({ orderBy: { id: 'desc' } }))[0]; // expect: prisma-first-materialization
}

export async function latestLimited() {
  return (await prisma.parcel.findMany({ orderBy: { id: 'desc' }, take: 1 }))[0]; // clean: prisma-first-materialization
}

export function pageWithCounts() {
  return prisma.parcel.findMany({ take: 20, include: { _count: { select: { events: true } } } }); // expect: prisma-relation-count-in-list
}

export function pageWithStatus() {
  return prisma.parcel.findMany({ take: 20, select: { id: true, status: true } }); // clean: prisma-relation-count-in-list
}

export async function urgent() {
  return (await prisma.parcel.findMany()).sort((left, right) => right.priority - left.priority).slice(0, 3); // expect: prisma-top-k-materialization
}

export function urgentLimited() {
  return prisma.parcel.findMany({ orderBy: { priority: 'desc' }, take: 3 }); // clean: prisma-top-k-materialization
}
