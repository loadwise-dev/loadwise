---
section: Changed
---

Reliability rule `payment-missing-idempotency-key` now also reports Adyen `payments`, `captureAuthorisedPayment` and `refundCapturedPayment` calls with no `idempotencyKey` request option, PayPal `captureAuthorizedPayment` and `refundCapturedPayment` calls with no `paypalRequestId`, legacy PayPal refund and authorization-capture requests executed without a `PayPal-Request-Id` header, and Stripe `subscriptions.create`, `topups.create` and `transfers.createReversal` calls with no `idempotencyKey`.
