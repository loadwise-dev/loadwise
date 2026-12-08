---
section: Changed
---

`webhook-body-without-verification` now covers PayPal, Svix, Standard Webhooks, GitHub and Twilio webhooks besides Stripe: a handler that reads the provider's signature header and writes request-body data through Prisma before any verifier call is reported, and the finding names the provider. An earlier call that receives the request headers, or the signature nested in an options object, now counts as possible verification.
