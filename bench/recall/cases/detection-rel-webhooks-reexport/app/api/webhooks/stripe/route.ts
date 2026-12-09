// Next.js route that re-exports a handler declared in another module; the finding sits on the export.
export { receive as POST } from '../../../../lib/stripe.js'; // expect: webhook-missing-idempotency-check
