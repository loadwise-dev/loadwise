package evidencefrontendseo

import "testing"

func TestCredentialWordBoundaries(t *testing.T) {
	for _, example := range []struct {
		name string
		want bool
	}{
		{"hmacSession", true}, {"csrfToken", true}, {"item2jwt", true},
		{"secret_key", true}, {"Nonce", true}, {"sessionStorage", true},
		{"tokenized", false}, {"JWT", false}, {"userID", false},
		{"item٢jwt", false}, {"🔑Signature", true}, {"", false},
	} {
		if got := IsCredentialName(example.name); got != example.want {
			t.Errorf("IsCredentialName(%q) = %t, want %t", example.name, got, example.want)
		}
	}
}
