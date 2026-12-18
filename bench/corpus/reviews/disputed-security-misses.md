# Disputed security misses

Two of the three known misses after 0.12.3 were security labels with disputed verdicts. An independent review re-read the pinned code before any detector change.

## Ghost `knex-raw-dynamic-text` (relabelled false positive)

`ghost/core/server/services/email-service/newsletter-email-event-storage.js:359` builds a `CASE` clause from `id` and `timestamp` and passes it to `knex.raw`.

- `id` is `email_recipients.id`, read back from the database through a bound lookup (`email-event-processor.js:235-241`). The Mailgun payload only supplies the values used in that lookup.
- `timestamp` is always `moment.utc(event.timestamp).format('YYYY-MM-DD HH:mm:ss')` (lines 50, 85 and 125). The output holds only digits and separators.

Neither value can carry quotes. The Directus `fields.ts:988` site, whose value is allowlist-checked before `knex.raw`, is labelled a false positive for the same reason. The site stays an unsafe pattern worth hardening, but it is not an injection. Detecting it would mean flagging untraced interpolation of locals in every internal `CASE` or `IN` builder, at a high precision cost.

## Directus `express-cookie-auth-missing-csrf` (relabelled false positive under the SameSite=Lax policy)

`api/src/controllers/shares.ts:54` sits in a router that issues session cookies and exposes state-changing share routes. Those routes authorize through `req.accountability`, which an app-wide middleware in another file derives from the session cookie.

The review found the routes hard to exploit at the default configuration. Both cookies default to `SameSite=Lax` (`packages/env/src/constants/defaults.ts:68,73`). The app only parses JSON bodies (`api/src/app.ts:242`), and CORS is off by default.

Policy: a session cookie that sets `SameSite=Lax` is not sent on cross-site POST, PUT, PATCH and DELETE requests, so those routes count as protected. The rule reports such a route as contextual (hidden by default, shown with `--include-contextual`) when the `Lax` value is visible next to the cookie middleware. A GET, HEAD or ALL route, a method that is not known, `SameSite=None` and a value the rule cannot see keep the default finding. `strict` still suppresses the finding.

The three Directus sites (`shares.ts:54` and the POST `/refresh` and `/logout` routes at `auth.ts:104,155`) are therefore labelled false positives together. The cookies default to `Lax` in another file (`defaults.ts`), so the rule may still report them by default; that shows as labelled false positives, not as a miss.
