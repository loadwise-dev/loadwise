package coreproject

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"math"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestRepositoryRelativePathWithLeadingDots(t *testing.T) {
	files := vfstest.FromMap(map[string]string{"/app/.git/HEAD": ""}, true)
	for path, want := range map[string]string{
		"/app/..fixtures/key.pem": "..fixtures/key.pem",
		"/app/../other/key.pem":   "key.pem",
	} {
		if got := RepositoryRelativePath(files, path, "/app", nil); got != want {
			t.Errorf("path %q: got %q, want %q", path, got, want)
		}
	}
}

// The expected values below were produced by running the TypeScript (dist/lib/security/*.js) on the same inputs.

func TestShannonEntropy(t *testing.T) {
	cases := []struct {
		value    string
		expected float64
	}{
		{"", 0},
		{"aaaa", 0},
		{"abcd", 2},
		{"aabbccdd", 2},
		{"héllo wörld", 3.027169118440619},
		// The probability divides by value.length, which counts the emoji as two UTF-16 units.
		{"abc😀😀", 1.7195392300411454},
	}
	for _, testCase := range cases {
		if got := ShannonEntropy(testCase.value); math.Abs(got-testCase.expected) > 1e-12 {
			t.Errorf("ShannonEntropy(%q) = %v, want %v", testCase.value, got, testCase.expected)
		}
	}
}

func TestIsSampleCredentialPath(t *testing.T) {
	cases := map[string]bool{
		"src/examples/a.ts":     true,
		"src/resample.ts":       false,
		"user.example.ts":       true,
		"docker-examples/x":     true,
		"__tests__/a":           true,
		`a\fixtures\b`:          true,
		"src/sampleService.ts":  false,
		"pkg/my-mock_data.json": true,
		"examples/app.ts":       true,
		"src/__tests__/a.ts":    true,
		"src/demo-data.ts":      true,
		"src/a.test.ts":         true,
		"fixtures/keys.pem":     true,
		".env.sample":           true,
		"src/latest.ts":         false,
		"src/contest/a.ts":      false,
		"src/demos2.ts":         false,
	}
	for path, expected := range cases {
		if got := IsSampleCredentialPath(path); got != expected {
			t.Errorf("IsSampleCredentialPath(%q) = %v, want %v", path, got, expected)
		}
	}
}

func TestIsPlaceholderBindingName(t *testing.T) {
	cases := map[string]bool{
		"keyPlaceholder":    true,
		"KEY_PLACEHOLDER":   true,
		"stakeholder":       false,
		"HTTPServer":        false,
		"dummyKey":          true,
		"prod-key":          false,
		"examples":          true,
		"a":                 false,
		"RSAPlaceholderKey": true,
	}
	for name, expected := range cases {
		if got := IsPlaceholderBindingName(name); got != expected {
			t.Errorf("IsPlaceholderBindingName(%q) = %v, want %v", name, got, expected)
		}
	}
}

func TestBindingNameBefore(t *testing.T) {
	cases := []struct {
		prefix   string
		expected string
		found    bool
	}{
		{`privateKey: "`, "privateKey", true},
		{"const secret_key = `", "secret_key", true},
		{`x = 1, 7y: "`, "y", true},
		{"plain text", "", false},
		{`"quoted-name" :`, "quoted-name", true},
		{"a:b = ", "b", true},
		{"$k =  ", "$k", true},
		{"const privateKey = \"", "privateKey", true},
		{"{ first: 1, \"second-key\": `", "second-key", true},
		{"9-1_key  :", "_key", true},
		{"privateKey (", "", false},
		{"123 =", "", false},
	}
	for _, testCase := range cases {
		got := BindingNameBefore(testCase.prefix)
		if (got != nil) != testCase.found || (got != nil && *got != testCase.expected) {
			t.Errorf("BindingNameBefore(%q) = %v, want %q (found %v)", testCase.prefix, got, testCase.expected, testCase.found)
		}
	}
}

func pemOf(label string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: label, Bytes: der}))
}

func TestHasCompletePrivateKey(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	secKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8Der, err := x509.MarshalPKCS8PrivateKey(ecKey)
	if err != nil {
		t.Fatal(err)
	}
	sec1Der, err := x509.MarshalECPrivateKey(secKey)
	if err != nil {
		t.Fatal(err)
	}
	publicDer, err := x509.MarshalPKIXPublicKey(&rsaKey.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	rsaPem := pemOf("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(rsaKey))
	rsaLines := strings.Split(rsaPem, "\n")
	truncated := strings.Join(rsaLines[:3], "\n") + "\n-----END RSA PRIVATE KEY-----"

	cases := []struct {
		name     string
		text     string
		expected bool
	}{
		{"pkcs1", rsaPem, true},
		{"pkcs8", pemOf("PRIVATE KEY", pkcs8Der), true},
		{"sec1", pemOf("EC PRIVATE KEY", sec1Der), true},
		{"truncated", truncated, false},
		{"public key under a private header", pemOf("PRIVATE KEY", publicDer), false},
		{"no key", "nothing here", false},
	}
	for _, testCase := range cases {
		if got := HasCompletePrivateKey(testCase.text); got != testCase.expected {
			t.Errorf("HasCompletePrivateKey(%s) = %v, want %v", testCase.name, got, testCase.expected)
		}
	}

	// The index is a UTF-16 offset: the accented letter is two bytes and one unit.
	prefix := "const é = `"
	text := prefix + rsaPem + "`"
	if !IsCompletePrivateKeyAt(text, len([]rune(prefix))) {
		t.Errorf("IsCompletePrivateKeyAt at the UTF-16 offset of the header = false, want true")
	}
}

func TestProviderCredentials(t *testing.T) {
	cases := []struct {
		token         string
		has           bool
		secretsOnly   bool
		marker        string
		markerPresent bool
	}{
		{"ghp_a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8", true, true, "ghp_", true},
		{"ghp_abcdefghijklmnopqrstuvwxyzabcdefghij", false, false, "ghp_", true},
		{"AKIAQ7XJ2KZ9M4TPB6RD", true, true, "AKIA", true},
		{"xoxb-1234567890-abcdefghij", false, false, "xoxb-", true},
		{"sk_" + "live_" + "Q7xJ2kZ9m4TpB6rDw3Vn8LcY5uH1", true, true, "sk_live_", true},
		{"SK" + "0123456789abcdef0123456789abcdef", false, false, "SK", true},
		{"hello world", false, false, "", false},
	}
	for _, testCase := range cases {
		if got := HasProviderCredential(testCase.token, nil, false); got != testCase.has {
			t.Errorf("HasProviderCredential(%q) = %v, want %v", testCase.token, got, testCase.has)
		}
		if got := HasProviderCredential(testCase.token, nil, true); got != testCase.secretsOnly {
			t.Errorf("HasProviderCredential(%q, secretsOnly) = %v, want %v", testCase.token, got, testCase.secretsOnly)
		}
		marker := ProviderTypeMarker(testCase.token)
		if (marker != nil) != testCase.markerPresent || (marker != nil && *marker != testCase.marker) {
			t.Errorf("ProviderTypeMarker(%q) = %v, want %q (present %v)", testCase.token, marker, testCase.marker, testCase.markerPresent)
		}
	}
	// A Twilio key SID is an identifier: it needs a Twilio word nearby, and then it is still not confirmed.
	if HasProviderCredential("twilio SK"+"0123456789abcdef0123456789abcdef", nil, false) {
		t.Errorf("a sample-looking Twilio key was reported")
	}
}

func TestLinesAround(t *testing.T) {
	letters := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}
	if got := LinesAround(letters, 5); got != "c\nd\ne\nf\ng\nh\ni" {
		t.Errorf("LinesAround middle = %q", got)
	}
	if got := LinesAround([]string{"a", "b"}, 0); got != "a\nb" {
		t.Errorf("LinesAround start = %q", got)
	}
	if got := LinesAround([]string{"a", "b", "c"}, 9); got != "" {
		t.Errorf("LinesAround past the end = %q", got)
	}
	starts := []int{0, 3, 6, 9, 12, 15, 18, 21, 24, 27}
	if got := TextLinesAround("l0\nl1\nl2\nl3\nl4\nl5\nl6\nl7\nl8\n", starts, 5); got != "l2\nl3\nl4\nl5\nl6\nl7\nl8\n" {
		t.Errorf("TextLinesAround middle = %q", got)
	}
	if got := TextLinesAround("a\nb", []int{0, 2}, 0); got != "a\nb" {
		t.Errorf("TextLinesAround start = %q", got)
	}
	if got := TextLinesAround("a\nb", []int{0, 2}, 20); got != "a\nb" {
		t.Errorf("TextLinesAround past the end = %q", got)
	}
}

func TestCsrfCoverage(t *testing.T) {
	plain, ok := CsrfVerdict(&MiddlewareVerdictValue{Kind: MiddlewareVerdictCsrf})
	if !ok || !CoversMethod(plain, "post") {
		t.Errorf("plain csrf must cover every method")
	}
	coverage, ok := CsrfVerdict(&MiddlewareVerdictValue{Kind: MiddlewareVerdictCoverage, ExcludedMethods: []string{"get", "post"}})
	if !ok || CoversMethod(coverage, "post") || !CoversMethod(coverage, "put") {
		t.Errorf("an excluded method must not be covered")
	}
	for _, kind := range []MiddlewareVerdictKind{MiddlewareVerdictCookie, MiddlewareVerdictStrict, MiddlewareVerdictCustom, MiddlewareVerdictPassive, MiddlewareVerdictUnknown} {
		if _, ok := CsrfVerdict(&MiddlewareVerdictValue{Kind: kind}); ok {
			t.Errorf("%s is not CSRF coverage", kind)
		}
	}
	if _, ok := CsrfVerdict(nil); ok {
		t.Errorf("undefined is not CSRF coverage")
	}
}

func TestCredentialPatterns(t *testing.T) {
	for _, name := range []string{"session", "sessionId", "__Host-sid", "access_token", "refresh-token", "jwt", "TOKEN"} {
		if !CredentialCookiePattern.Test(name) {
			t.Errorf("CredentialCookiePattern must match %q", name)
		}
	}
	for _, name := range []string{"theme", "token\n", "sessions"} {
		if CredentialCookiePattern.Test(name) {
			t.Errorf("CredentialCookiePattern must not match %q", name)
		}
	}
	if !SessionIdentityPattern.Test("userId") || SessionIdentityPattern.Test("userName") {
		t.Errorf("SessionIdentityPattern mismatch")
	}
}

func TestLongRunsOfNameCharactersStayLinear(t *testing.T) {
	if BindingNameBefore(strings.Repeat("a", 200_000)) != nil || IsPlaceholderBindingName(strings.Repeat("A", 200_000)) {
		t.Error("a long run is neither a binding nor a placeholder")
	}
}

func TestLongRunsOfNameCharactersAreScannedInLinearTime(t *testing.T) {
	const length = 200_000
	if name := BindingNameBefore(strings.Repeat("a", length)); name != nil {
		t.Error("a run without a colon or equals sign has no binding name")
	}
	if IsPlaceholderBindingName(strings.Repeat("A", length)) {
		t.Error("a run of capitals is not a placeholder word")
	}
}
