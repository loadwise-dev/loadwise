// The re-exported handler only reads, so the route is quiet.
export { status as POST } from '../../../../lib/stripe.js'; // clean: webhook-missing-idempotency-check
