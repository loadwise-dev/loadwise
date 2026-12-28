import { NestFactory } from '@nestjs/core';
import { FastifyAdapter } from '@nestjs/platform-fastify';
async function main() {
  const app = await NestFactory.create({}, new FastifyAdapter());
  await app.listen(3000);
}
