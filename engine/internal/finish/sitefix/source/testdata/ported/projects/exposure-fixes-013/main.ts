import * as nest from '@nestjs/common';
export const pipe = new nest.ValidationPipe({ whitelist: true });