import { Module } from '@nestjs/common';
import { RouterModule } from '@nestjs/core';
import { OtherModule } from './modules';

const childRoutes = [{ path: 'webhook-in', module: OtherModule }];

@Module({
  imports: [
    OtherModule,
    RouterModule.register([{ path: 'webhook', children: childRoutes }]),
    RouterModule.register([{ path: '', module: OtherModule }]),
  ],
})
export class SecondModule {}
