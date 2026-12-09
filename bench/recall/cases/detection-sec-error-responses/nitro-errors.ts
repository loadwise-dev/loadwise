// Nitro endpoints that report failed account sign-ups.
import { defineEventHandler, createError } from 'h3';
import { PrismaClient } from '@prisma/client';

const prisma = new PrismaClient();

export const signUp = defineEventHandler(async () => {
  try {
    return await prisma.user.create({ data: {} });
  } catch (err) {
    throw createError({ statusCode: 500, data: { reason: err.message } }); // expect: database-error-in-response
  }
});

export const invite = defineEventHandler(async () => {
  try {
    return await prisma.user.create({ data: {} });
  } catch (err) {
    throw createError({ statusCode: 409, data: { reason: err.message } }); // clean: database-error-in-response
  }
});
