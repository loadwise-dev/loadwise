// Lower-case signature header -> the provider named in the finding. Each header is sent only by
// that provider's signed webhooks, so reading it marks the handler as one that must verify.
const signatureHeaders = new Map([
  ['paypal-transmission-sig', 'PayPal'],
  ['stripe-signature', 'Stripe'],
  ['svix-signature', 'Svix'],
  // The unbranded Standard Webhooks header, which the svix SDK also verifies.
  ['webhook-signature', 'Standard Webhooks'],
  ['x-hub-signature', 'GitHub'],
  ['x-hub-signature-256', 'GitHub'],
  ['x-twilio-signature', 'Twilio'],
]);

function signatureProvider(header: string): string | undefined {
  return signatureHeaders.get(header.toLowerCase());
}

export { signatureProvider };
