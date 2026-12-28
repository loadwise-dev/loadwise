import { Module } from '@nestjs/common';
import { RouterModule } from '@nestjs/core';
import { WebhooksModule, OtherModule } from './modules';

@Module({
  imports: [
    WebhooksModule,
    OtherModule,
    RouterModule.register([
      { module: WebhooksModule, path: 'webhooks' },
      { module: OtherModule, path: '/webhooks/other', children: [] },
    ]),
  ],
})
export class FourthModule {}
