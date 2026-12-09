// SvelteKit keeps a leading-underscore folder in the URL, so this is the `/_webhooks/paddle` route.
import { Payment } from '../../../../models.js';

export async function POST({ request }: { request: Request }) {
  const event = (await request.json()) as { id: string };
  await Payment.create({ eventId: event.id }); // expect: webhook-missing-idempotency-check
  return new Response(null, { status: 200 });
}

export async function PUT({ request }: { request: Request }) {
  const event = (await request.json()) as { id: string };
  await Payment.updateOne({ eventId: event.id }, { status: 'paid' }); // clean: webhook-missing-idempotency-check
  return new Response(null, { status: 200 });
}
