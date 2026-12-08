// SvelteKit and Nitro endpoints for the account pages.
import { json, error } from '@sveltejs/kit';
import { defineEventHandler, createError } from 'h3';
import { PrismaClient } from '@prisma/client';

const prisma = new PrismaClient();

export async function GET() {
  try {
    return json(await prisma.user.findMany());
  } catch (err) {
    error(500, err.stack); // expect: error-stack-in-response
  }
}

export async function POST() {
  try {
    return json(await prisma.user.create({ data: {} }));
  } catch (err) {
    error(500, 'Could not create the user'); // clean: error-stack-in-response
  }
}

export const profile = defineEventHandler(async () => {
  try {
    return await prisma.user.findMany();
  } catch (err) {
    return { error: err.message }; // expect: database-error-in-response
  }
});

export const settings = defineEventHandler(async () => {
  try {
    return await prisma.user.findMany();
  } catch (err) {
    throw createError({ statusCode: 500, statusMessage: 'Settings unavailable', cause: err }); // clean: error-stack-in-response
  }
});
