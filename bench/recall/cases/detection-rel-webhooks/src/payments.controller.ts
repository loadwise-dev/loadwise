// NestJS controller: the webhook method inserts each delivery; the order endpoint is not a webhook.
import { Body, Controller, Post } from '@nestjs/common';
import { Payment } from '../models.js';

@Controller('payments')
export class PaymentsController {
  @Post('webhook')
  async webhook(@Body() event: { id: string }) {
    await Payment.create({ eventId: event.id }); // expect: webhook-missing-idempotency-check
  }

  @Post('orders')
  async order(@Body() order: { id: string }) {
    await Payment.create({ orderId: order.id }); // clean: webhook-missing-idempotency-check
  }
}
