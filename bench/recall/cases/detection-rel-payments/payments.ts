// Checkout service that charges and refunds through Stripe, Adyen and PayPal. Positives move money
// with no idempotency key; negatives pass a key, reuse prepared options or set the PayPal request id.
import Stripe from 'stripe';
import { CheckoutAPI, Client } from '@adyen/api-library';
import { Client as PayPalClient, PaymentsController } from '@paypal/paypal-server-sdk';
import paypal from '@paypal/checkout-server-sdk';

const stripe = new Stripe(process.env.STRIPE_SECRET_KEY ?? '');
const checkout = new CheckoutAPI(new Client({ environment: 'TEST' }));
const payments = new PaymentsController(new PayPalClient({ environment: 'Sandbox' }));
const legacyClient = new paypal.core.PayPalHttpClient({});

export async function subscribe(customer: string, price: string) {
  return stripe.subscriptions.create({ customer, items: [{ price }] }); // expect: payment-missing-idempotency-key
}

export async function subscribeOnce(customer: string, price: string, orderId: string) {
  return stripe.subscriptions.create({ customer, items: [{ price }] }, { idempotencyKey: `sub-${orderId}` }); // clean: payment-missing-idempotency-key
}

export async function confirmIntent(intentId: string) {
  return stripe.paymentIntents.confirm(intentId); // clean: payment-missing-idempotency-key
}

export async function chargeCard(amount: number, reference: string) {
  return checkout.PaymentsApi.payments({ amount: { value: amount, currency: 'EUR' }, reference }); // expect: payment-missing-idempotency-key
}

export async function chargeCardOnce(amount: number, reference: string) {
  const requestOptions = { idempotencyKey: `pay-${reference}` };
  return checkout.PaymentsApi.payments({ amount: { value: amount, currency: 'EUR' }, reference }, requestOptions); // clean: payment-missing-idempotency-key
}

export async function refundAdyen(pspReference: string, amount: number) {
  return checkout.ModificationsApi.refundCapturedPayment(pspReference, { amount: { value: amount, currency: 'EUR' } }); // expect: payment-missing-idempotency-key
}

export async function refundPayPal(captureId: string) {
  return payments.refundCapturedPayment({ captureId, body: {} }); // expect: payment-missing-idempotency-key
}

export async function refundPayPalOnce(captureId: string, refundId: string) {
  return payments.refundCapturedPayment({ captureId, paypalRequestId: refundId, body: {} }); // clean: payment-missing-idempotency-key
}

export async function refundLegacy(captureId: string) {
  const request = new paypal.payments.CapturesRefundRequest(captureId);
  request.requestBody({});
  return legacyClient.execute(request); // expect: payment-missing-idempotency-key
}

export async function refundLegacyOnce(captureId: string, refundId: string) {
  const request = new paypal.payments.CapturesRefundRequest(captureId);
  request.payPalRequestId(refundId);
  return legacyClient.execute(request); // clean: payment-missing-idempotency-key
}
