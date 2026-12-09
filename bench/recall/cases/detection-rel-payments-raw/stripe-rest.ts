// Stripe's REST API called with fetch instead of the SDK. A charge POST without an Idempotency-Key
// header can charge twice when a timed-out request is retried; the keyed refund cannot.
const STRIPE = 'https://api.stripe.com/v1';

export async function charge(body: URLSearchParams) {
  return fetch('https://api.stripe.com/v1/charges', { method: 'POST', body }); // expect: payment-missing-idempotency-key
}

export async function refund(body: URLSearchParams, attemptId: string) {
  const headers = { 'Idempotency-Key': `refund-${attemptId}` };
  return fetch('https://api.stripe.com/v1/refunds', { method: 'POST', headers, body }); // clean: payment-missing-idempotency-key
}

export async function customer(body: URLSearchParams) {
  return fetch(`${STRIPE}/customers`, { method: 'POST', body });
}
