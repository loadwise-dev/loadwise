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

## January 2027: eleven labels relabelled false positive

These labels were re-read against the pinned code after the security rules learned to prove more of their findings. None of them describes something a caller could exploit.

- **documenso `postmessage-missing-origin-check`, six `missed` labels** (`embed-document-signing-page-v1.tsx:178,224,306,322` and `multisign+/_index.tsx:144,161`). The message sends a recipient token to the parent with a `*` target. The parent chose that token: it is in the path or the query of the URL the parent embedded. `embed-direct-template-client-page.tsx:241` stays `missed`. Its token belongs to a document created while the page was open, so the parent did not have it.
- **documenso `secret-compared-non-constant-time`** (`session-status.ts:38,45`). Both compare a signed cookie with a query parameter of the same request. The value of a signed cookie is readable next to its signature, so the caller already knows both sides.
- **novu `nest-validation-without-whitelist`** (`apps/worker/src/bootstrap.ts:40`). The worker's only controller is a health check whose GET route takes no parameters.
- **cal.com `secret-in-url-query`** (`cron-tester.ts:9` and `setTokenInCalCom.ts:32`). A development script and an example app call a hard-coded `http://localhost` address, so the URL stays on that machine.
