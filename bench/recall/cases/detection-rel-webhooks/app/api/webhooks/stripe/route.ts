// Next.js route handler for Stripe events. The POST handler records each delivery with a plain
// insert, so a redelivered event is applied twice; the status check only updates.
import { Payment } from '../../../../models.js';

export async function POST(request: Request) {
  const event = (await request.json()) as { id: string; type: string };
  await Payment.create({ eventId: event.id, type: event.type }); // expect: webhook-missing-idempotency-check
  return new Response(null, { status: 200 });
}

export async function PUT(request: Request) {
  const event = (await request.json()) as { id: string };
  await Payment.updateOne({ eventId: event.id }, { status: 'paid' }); // clean: webhook-missing-idempotency-check
  return new Response(null, { status: 200 });
}
