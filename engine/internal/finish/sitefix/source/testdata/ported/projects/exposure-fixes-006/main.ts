import { ValidationPipe } from '@nestjs/common';
export const pipe = new ValidationPipe({ whitelist: false });