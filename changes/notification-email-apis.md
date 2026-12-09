---
section: Changed
---

Performance rule `notification-send-in-loop` now also checks Resend `emails.send` (and its alias `emails.create`) and Postmark `sendEmail`/`sendEmailWithTemplate`, pointing at `resend.batch.send` and `sendEmailBatch`, and reports Mailgun `messages.create` in a loop as contextual, since its batch form is one message with per-recipient variables.
