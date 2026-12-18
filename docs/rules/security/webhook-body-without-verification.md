---
id: webhook-body-without-verification
title: webhook-body-without-verification
description: "A signed webhook (Stripe, PayPal, GitHub and others) writes request-body data before visible verification."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

Reports an Express POST handler that reads a provider's webhook signature header and writes data from the request body through a recognized Prisma client before any call that receives the request, its headers, its body or the signature. The rule checks locally inspectable Express apps and leaves mounted routers and unresolved middleware unclassified. Routes with a generic webhook name alone stay quiet.

| Provider          | Signature header                                         | Verifier the rule expects before the write                                                   |
| ----------------- | -------------------------------------------------------- | -------------------------------------------------------------------------------------------- |
| Stripe            | `Stripe-Signature`                                       | `stripe.webhooks.constructEvent(rawBody, signature, secret)`                                 |
| PayPal            | `PAYPAL-TRANSMISSION-SIG`                                | the `verify-webhook-signature` API, or the SDK verify call, given the transmission headers   |
| Svix              | `svix-signature`                                         | `new Webhook(secret).verify(payload, req.headers)`                                           |
| Standard Webhooks | `webhook-signature`                                      | the same svix `Webhook.verify`, or another Standard Webhooks library                         |
| GitHub            | `X-Hub-Signature-256` (and the legacy `X-Hub-Signature`) | `@octokit/webhooks` `verify(payload, signature)` or an HMAC check                            |
| Twilio            | `X-Twilio-Signature`                                     | `twilio.validateRequest(authToken, signature, url, params)` or `twilio.webhook()` middleware |

The header read may go through a `const` copy of the headers (`const headers = req.headers` or `const { headers } = req`), and the header name may be a string `const`, also one imported from another module.

Any earlier call that receives the request, its headers, body data or the signature (also nested in an options object) counts as possible verification, so custom verifiers stay quiet.

Left out:

- Braintree: the payload arrives as the opaque `bt_payload` blob, which only `gateway.webhookNotification.parse(bt_signature, bt_payload)` decodes, so a handler cannot write its data without the verifier.
- Adyen: notifications arrive as a `notificationItems` batch the handler loops over, and many setups verify with basic auth through a plain comparison, so the rule cannot tell a missing `HmacValidator.validateHMAC` check from a verified one.

Verify the raw request with the provider's SDK and use the verified event for the write. Check custom verification at a parent router or gateway before changing the handler. The finding is contextual and has no automatic key or signature edit. [Stripe signature verification](https://docs.stripe.com/webhooks/signature)

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{ "rules": { "webhook-body-without-verification": "off" } }
```
