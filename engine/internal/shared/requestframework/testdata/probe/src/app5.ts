import { Module } from '@nestjs/common';
import { RouterModule as Router } from '@nestjs/core';
import * as core from '@nestjs/core';
import { WebhooksModule, ListedModule } from './modules';

const controllersList = [WebhooksModule];
const routes = [{ path: 'webhooks', module: ListedModule }];

@Module({
  imports: [
    ...controllersList,
    ListedModule,
    Router.register([{ path: 'webhooks', module: WebhooksModule }]),
    core.RouterModule.register([{ path: 'webhook-two', module: ListedModule }]),
  ],
})
export class FifthModule {}
