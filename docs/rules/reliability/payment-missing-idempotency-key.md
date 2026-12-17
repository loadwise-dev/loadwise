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

- **Stripe** (`stripe`): `paymentIntents.create`, `charges.create`, `refunds.create`, `transfers.create`, `transfers.createReversal`, `payouts.create`, `subscriptions.create` and `topups.create` with no `{ idempotencyKey }` options argument. For `transfers.createReversal(id, params, options)` the options are the third argument once one is passed.
- **Adyen** (`@adyen/api-library`): `PaymentsApi.payments`, `ModificationsApi.captureAuthorisedPayment` and `ModificationsApi.refundCapturedPayment` with no `{ idempotencyKey }` request options.
- **PayPal** (`@paypal/paypal-server-sdk`): `PaymentsController.captureAuthorizedPayment` and `PaymentsController.refundCapturedPayment` with no `paypalRequestId` in the request.
- **PayPal legacy** (`@paypal/checkout-server-sdk`): a `const` set to `new paypal.payments.CapturesRefundRequest(...)` or `AuthorizationsCaptureRequest(...)` and passed to the SDK client's `execute()` (a `PayPalHttpClient`; a project wrapper or interface may set the header and stays quiet), when the function only calls `requestBody()` or `prefer()` on it or writes another header (`request.headers['Content-Type'] = …`). The request may be wrapped in parentheses or a type assertion, and `execute` may be bound (`const execute = client.execute.bind(client)`). Calling `payPalRequestId()`, writing the `PayPal-Request-Id` header, or passing the request to another function before `execute()` counts as setting the header; doing so after `execute()` in the same function does not, unless a loop sends the request again.
- **Stripe REST API without the SDK**: a global `fetch` or `globalThis.fetch` with `method: 'POST'`, or a default `axios` `post()`, `request()` or `axios(config)` POST, to `https://api.stripe.com/v1/` `payment_intents`, `charges`, `refunds`, `transfers`, `transfers/{id}/reversals`, `payouts`, `subscriptions` or `topups`, with no `Idempotency-Key` in the call options. The URL must be a string, a template or a chain of `const` aliases resolving to one. The rule reads Fetch header tuples and explicit undefined headers and recognizes explicit Axios header values that are omitted during serialization (`undefined`, `null` and `false`). Header variables, `Headers` objects and dynamic entries are treated as unknown. The rule flags a preceding Axios request interceptor in the same block for review, including one registered through a constant alias of the Axios import, when the callback unconditionally deletes the key and returns the same config. It recognizes the case-insensitive AxiosHeaders deletion method. A literal `Idempotency-Key` header, a `const` holding one, or a literal POST default is reported: one key for every payment makes Stripe replay the first response; the key must be unique per operation. Verify unknown Axios defaults and request interceptors before changing a contextual finding. Stripe retries must reuse the same key for the same operation. The rule also flags a UUID generated directly in a literal header inside an inline `p-retry` callback using implicit defaults or an empty retry options object.

Options passed as a variable are assumed to carry the key, since they are often built once and reused. A spread is too, unless it is a tuple of fixed length that ends before the options position (`...[params]`). `undefined`, `void 0` and `null` options pass no key.

Left out on purpose:

- Stripe `paymentIntents.confirm`, `paymentIntents.capture` and `invoices.pay`, Adyen cancels and PayPal `captureOrder`: the provider rejects a second call on an object already in the target state, so a retry moves no money twice.
- PayPal `createOrder`: an order moves no money until it is captured. A single-step order that carries a `payment_source` does charge at once, but that depends on the request body and is not checked.
- Braintree: the Node SDK has no idempotency key; duplicates are prevented with `orderId` and the gateway's duplicate-transaction setting.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "payment-missing-idempotency-key": "off" }
}
```
