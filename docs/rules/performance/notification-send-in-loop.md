---
id: notification-send-in-loop
title: notification-send-in-loop
description: "A push, email or Firebase message is sent once per loop iteration instead of in one batch."
checker: performance
group: "Source checks"
impact: high
fixable: inline
---

## What it flags

A firebase-admin, SendGrid, Expo, OneSignal, SNS, Resend (`emails.send` and its alias `emails.create`) or Postmark (`sendEmail`, `sendEmailWithTemplate`) send runs once per loop item where the provider has a batch API. nodemailer, web-push, Twilio, SES and Mailgun (`mailgun.js` `messages.create`) sends are marked lower confidence because their batch shape depends on the content; a Mailgun loop fits one batched message only when the per-recipient differences fit in `recipient-variables`. Providers are recognised from their types.

Not checked: the deprecated `mailgun-js` package and the pre-1.0 Resend `sendEmail` method, which current projects no longer use, and Resend broadcasts, which already send one message to a whole audience.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "notification-send-in-loop": "off" }
}
```
