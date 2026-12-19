import { Module } from '@nestjs/common';
import { RouterModule } from '@nestjs/core';
import { WebhooksModule } from './modules';

@Module({
  imports: [
    WebhooksModule,
    RouterModule.register([
      { path: 'webhooks', module: WebhooksModule },
      { path: 'dyn', ...({} as object) },
    ]),
  ],
})
export class ThirdModule {}
