package filesindex

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	mathrand "math/rand/v2"
	"strings"
	"testing"
)

const bodyAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// secretBody is text that looks like a generated secret. It is the same on every run: about one random body in a hundred
// has too little entropy to be reported.
func secretBody(length int) string {
	random := mathrand.New(mathrand.NewPCG(1, uint64(length)))
	body := make([]byte, length)
	for index := range body {
		body[index] = bodyAlphabet[random.IntN(len(bodyAlphabet))]
	}
	return string(body)
}

func rsaPkcs8(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func TestTemplateSamplesAreContextual(t *testing.T) {
	secret := secretBody(40)
	text := strings.Join([]string{
		"# THIS IS A SAMPLE KEY AND SHOULD NEVER BE USED FOR PRODUCTION",
		"SIGNING_SECRET=" + secret,
		"",
		"ENCRYPTION_SECRET=" + secret,
		"",
		"# Optional OAuth app",
		"GITHUB_CLIENT_ID=" + secretBody(20),
		"",
		"GITHUB_CLIENT_SECRET=" + secret,
	}, "\n")
	want := []struct {
		line       int
		contextual bool
	}{{2, true}, {4, true}, {9, false}}
	for _, name := range []string{".env.example", ".env.example.development"} {
		findings := CheckSecrets(name, text, nil)
		if len(findings) != len(want) {
			t.Fatalf("%s: got %d findings, want %d", name, len(findings), len(want))
		}
		for index, finding := range findings {
			line := finding.Int("line")
			contextual := finding.String("contextualReason") != ""
			if line != want[index].line || contextual != want[index].contextual {
				t.Errorf("%s: finding %d = (%d, %v), want (%d, %v)", name, index, line, contextual, want[index].line, want[index].contextual)
			}
		}
	}
	if reason := CheckSecrets(".env.example", text, nil)[0].String("contextualReason"); reason != templateSampleReason {
		t.Errorf("sample reason = %q", reason)
	}
}

func TestLocalhostCertificateKeyIsContextual(t *testing.T) {
	key := rsaPkcs8(t)
	local := CheckSecrets("localhost.pem", key, nil)
	if len(local) != 1 {
		t.Fatalf("localhost.pem: got %d findings", len(local))
	}
	if reason := local[0].String("contextualReason"); reason != "Private key of a localhost development certificate." {
		t.Errorf("localhost.pem reason = %q", reason)
	}
	if confidence := local[0].String("confidence"); confidence != "" {
		t.Errorf("localhost.pem confidence = %q, want none", confidence)
	}
	server := CheckSecrets("server.key", key, nil)
	if len(server) != 1 || server[0].String("contextualReason") != "" {
		t.Fatalf("server.key: %v", server)
	}
	if confidence := server[0].String("confidence"); confidence != "confirmed" {
		t.Errorf("server.key confidence = %q, want confirmed", confidence)
	}
}

func TestLocalhostCertificateName(t *testing.T) {
	for _, name := range []string{"localhost.pem", "localhost-key.pem", "localhost.key", "LOCALHOST_dev.pem"} {
		if !localhostCertificateName.Test(name) {
			t.Errorf("%s should be a localhost certificate", name)
		}
	}
	for _, name := range []string{"server.key", "mylocalhost.pem", "localhost.crt"} {
		if localhostCertificateName.Test(name) {
			t.Errorf("%s should not be a localhost certificate", name)
		}
	}
}

func TestNavigationQuery(t *testing.T) {
	for _, text := range []string{"`https://x/v4/tags?redirect_uri=${v}`", "'/a?next=' + v", "`/a?b=1&returnTo=${v}`"} {
		if !navigationQuery.Test(text) {
			t.Errorf("%s should name a navigation query field", text)
		}
	}
	for _, text := range []string{"`https://x/oauth/token?grant_type=code&code=${v}`", "'https://x/links?' + v"} {
		if navigationQuery.Test(text) {
			t.Errorf("%s should not name a navigation query field", text)
		}
	}
}
