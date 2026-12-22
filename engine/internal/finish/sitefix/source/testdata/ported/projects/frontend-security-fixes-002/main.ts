import { NestFactory } from '@nestjs/core';
async function main() {
  const app = await NestFactory.create({});
  await app.listen(3000);
}
