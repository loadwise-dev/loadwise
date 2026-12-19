// Port of lib/security/exposure/webhook-providers.ts.
package exposuremass

import "github.com/microsoft/typescript-go/loadwise/internal/jskit"

// Lower-case signature header -> the provider named in the finding. Each header is sent only by
// that provider's signed webhooks, so reading it marks the handler as one that must verify.
var signatureHeaders = map[string]string{
	"paypal-transmission-sig": "PayPal",
	"stripe-signature":        "Stripe",
	"svix-signature":          "Svix",
	// The unbranded Standard Webhooks header, which the svix SDK also verifies.
	"webhook-signature":   "Standard Webhooks",
	"x-hub-signature":     "GitHub",
	"x-hub-signature-256": "GitHub",
	"x-twilio-signature":  "Twilio",
}

// SignatureProvider returns the provider a lower-cased signature header belongs to; ok is false for undefined.
func SignatureProvider(header string) (provider string, ok bool) {
	provider, ok = signatureHeaders[jskit.ToLowerCase(header)]
	return provider, ok
}
