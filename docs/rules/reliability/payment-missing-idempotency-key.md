---
id: payment-missing-idempotency-key
title: payment-missing-idempotency-key
description: "A Stripe, Adyen or PayPal call that moves money has no idempotency key, so a retry can charge, refund or pay out twice."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A Stripe, Adyen or PayPal call that moves money has no idempotency key, so a retry can charge, refund or pay out twice.

The rule recognizes each SDK from the package that declares the call, so a project object with the same method names stays quiet:

- **Stripe** (`stripe`): `paymentIntents.create`, `charges.create`, `refunds.create`, `transfers.create`, `transfers.createReversal`, `payouts.create`, `subscriptions.create` and `topups.create` with no `{ idempotencyKey }` options argument.
- **Adyen** (`@adyen/api-library`): `PaymentsApi.payments`, `ModificationsApi.captureAuthorisedPayment` and `ModificationsApi.refundCapturedPayment` with no `{ idempotencyKey }` request options.
- **PayPal** (`@paypal/paypal-server-sdk`): `PaymentsController.captureAuthorizedPayment` and `PaymentsController.refundCapturedPayment` with no `paypalRequestId` in the request.
- **PayPal legacy** (`@paypal/checkout-server-sdk`): a `const` set to `new paypal.payments.CapturesRefundRequest(...)` or `AuthorizationsCaptureRequest(...)` and passed to the SDK client's `execute()` (a `PayPalHttpClient`; a project wrapper or interface may set the header and stays quiet), when the function only calls `requestBody()` or `prefer()` on it. Calling `payPalRequestId()`, writing `headers`, or passing the request to another function counts as setting the header.
- **Stripe REST API without the SDK**: a global `fetch` with `method: 'POST'`, or a default `axios` `post()`, `request()` or `axios(config)` POST, to `https://api.stripe.com/v1/` `payment_intents`, `charges`, `refunds`, `transfers`, `transfers/{id}/reversals`, `payouts`, `subscriptions` or `topups`, with no `Idempotency-Key` in the call options. The URL must be a string, a template or a `const` holding one. Headers given as a variable, a `Headers` object or a spread are assumed to carry the key. Axios defaults and request interceptors are outside this analysis. Stripe retries must reuse the same key for the same operation.

Options passed as a variable or a spread are assumed to carry the key, since they are often built once and reused.

Left out on purpose:

- Stripe `paymentIntents.confirm`, `paymentIntents.capture` and `invoices.pay`, Adyen cancels and PayPal `captureOrder`: the provider rejects a second call on an object already in the target state, so a retry moves no money twice.
- PayPal `createOrder`: an order moves no money until it is captured. A single-step order that carries a `payment_source` does charge at once, but that depends on the request body and is not checked.
- Braintree: the Node SDK has no idempotency key; duplicates are prevented with `orderId` and the gateway's duplicate-transaction setting.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "payment-missing-idempotency-key": "off" }
}
```
