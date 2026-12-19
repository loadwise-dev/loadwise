// Port of lib/security/auth-crypto/rule-ids.ts.
//
// Rule id -> { needs }: the weakest recognition the rule accepts ('syntax', 'import' or 'types';
// see bindings.cjs).
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
package requestforgeryupload

// RuleIdNeeds is one entry of the default export, kept as a slice to preserve the key order.
type RuleIdNeeds struct {
	RuleId string
	Needs  string
}

var Default = []RuleIdNeeds{
	{"auth-route-without-rate-limit", "syntax"},
	{"bcrypt-low-cost", "import"},
	{"discarded-signature-verification-result", "import"},
	{"hardcoded-secret", "syntax"},
	{"insecure-cipher", "import"},
	{"insecure-random-for-secret", "syntax"},
	{"jwt-decode-for-auth", "import"},
	{"jwt-none-algorithm", "syntax"},
	{"jwt-sign-without-expiry", "import"},
	{"jwt-verify-without-algorithms", "import"},
	{"plaintext-password-storage", "syntax"},
	{"secret-compared-non-constant-time", "import"},
	{"tls-verification-disabled", "syntax"},
	{"weak-hash", "import"},
	{"weak-password-hash", "import"},
}
