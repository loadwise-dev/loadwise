package authcryptoplaintext

import "testing"

func TestTokenExchangeReasonFor(t *testing.T) {
	for _, path := range []string{"/oauth/token", "/auth/token", "queue-token", "/token"} {
		if reason := TokenExchangeReasonFor(path, nil); reason != tokenExchangeReason {
			t.Errorf("%s: reason = %q, want the token exchange reason", path, reason)
		}
	}
	for _, path := range []string{"/login", "/auth/token/login", "/users", "/otp"} {
		if reason := TokenExchangeReasonFor(path, nil); reason != "" {
			t.Errorf("%s: reason = %q, want none", path, reason)
		}
	}
	for _, text := range []string{"password", "passwd", "passphrase", "newPassword"} {
		if !passwordInput.Test(text) {
			t.Errorf("%s should read a password", text)
		}
	}
}
