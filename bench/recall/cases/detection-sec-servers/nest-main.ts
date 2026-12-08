// NestJS bootstrap on Express with cookie-parser and no header or compression middleware.
import { NestFactory } from '@nestjs/core';
import cookieParser from 'cookie-parser';
import { AppModule } from './nest-account.controller.js';

async function bootstrap() {
  const app = await NestFactory.create(AppModule);
  app.use(cookieParser());
  await app.listen(3004); // expect: express-missing-helmet expect: express-missing-compression
}
void bootstrap();
