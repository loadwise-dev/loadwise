import { Module } from '@nestjs/common';
import { RouterModule } from '@nestjs/core';
import { WebhooksModule, OtherModule, LateModule, ListedModule, DynamicModule } from './modules';

@Module({
  imports: [
    WebhooksModule,
    OtherModule,
    LateModule,
    ListedModule,
    DynamicModule.forRoot(),
    RouterModule.register([
      { path: 'webhooks', module: WebhooksModule },
      { path: 'api', children: [{ path: 'v1/', children: [{ path: 'hooks/webhook', module: DynamicModule }] }] },
      { path: 'stripe-webhook', module: ListedModule },
      { path: 'x', module: LateModule },
    ]),
    RouterModule.register([{ path: 'later-webhook', module: LateModule }]),
  ],
})
export class AppModule {}
