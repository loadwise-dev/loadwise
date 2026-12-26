import { Module, Controller } from '@nestjs/common';

@Controller('stripe')
export class StripeController {}
@Controller('plain')
export class PlainController {}
@Controller('extra')
export class ExtraController {}
@Controller('late')
export class LateController {}
@Controller('listed')
export class ListedController {}
@Controller('spread')
export class SpreadController {}

@Module({ controllers: [StripeController] })
export class WebhooksModule {}
@Module({ controllers: [PlainController] })
export class OtherModule {}
@Module({ controllers: [LateController] })
export class LateModule {}
const sharedControllers = [ListedController];
@Module({ controllers: [...sharedControllers, SpreadController] })
export class ListedModule {}

@Module({})
export class DynamicModule {
  static forRoot() {
    return { module: DynamicModule, controllers: [ExtraController] };
  }
}
