// Stripe webhook handlers shared by the route files. `receive` records each delivery with a plain
// insert; `status` only reads.
import { Payment } from '../models.js';

export async function receive(request: Request) {
  const event = (await request.json()) as { id: string; type: string };
  await Payment.create({ eventId: event.id, type: event.type });
  return new Response(null, { status: 200 });
}

export async function status(request: Request) {
  const event = (await request.json()) as { id: string };
  await Payment.findOne({ eventId: event.id });
  return new Response(null, { status: 200 });
}
