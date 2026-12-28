package filesindex

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// Cases of the TypeScript files-secrets tests.

func randomBytes(t *testing.T, length int) []byte {
	t.Helper()
	bytes := make([]byte, length)
	if _, err := rand.Read(bytes); err != nil {
		t.Fatal(err)
	}
	return bytes
}

func pemText(label string, bytes []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: label, Bytes: bytes}))
}

// sshString is the length-prefixed string of the OpenSSH key format.
func sshString(content []byte) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(content))), content...)
}

func openSSHKey(t *testing.T, keyCount int, privateSection []byte) string {
	container := []byte("openssh-key-v1\x00")
	for _, field := range []string{"none", "none", ""} {
		container = append(container, sshString([]byte(field))...)
	}
	container = binary.BigEndian.AppendUint32(container, uint32(keyCount))
	for range keyCount {
		container = append(container, sshString(randomBytes(t, 51))...)
	}
	return pemText("OPENSSH PRIVATE KEY", append(container, sshString(privateSection)...))
}

// pgpBlock holds one new-format OpenPGP packet with a random body.
func pgpBlock(t *testing.T, packetTag byte) string {
	const bodyLength = 60
	packet := append([]byte{0xc0 | packetTag, bodyLength}, randomBytes(t, bodyLength)...)
	return "-----BEGIN PGP PRIVATE KEY BLOCK-----\n\n" + base64.StdEncoding.EncodeToString(packet) + "\n-----END PGP PRIVATE KEY BLOCK-----\n"
}

// encryptedPkcs8 is an EncryptedPrivateKeyInfo (PBES2) around random cipher text.
func encryptedPkcs8(t *testing.T) string {
	const cipherTextLength = 256
	encoded, err := asn1.Marshal(struct {
		Algorithm pkix.AlgorithmIdentifier
		Data      []byte
	}{pkix.AlgorithmIdentifier{Algorithm: asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 13}}, randomBytes(t, cipherTextLength)})
	if err != nil {
		t.Fatal(err)
	}
	return pemText("ENCRYPTED PRIVATE KEY", encoded)
}

func confidences(findings []model.FileFinding) []string {
	got := []string{}
	for _, finding := range findings {
		got = append(got, finding.String("confidence"))
	}
	return got
}

func TestProviderTokensAndCompleteKeysAreConfirmedInEnvFiles(t *testing.T) {
	githubToken := "ghp_" + "q7Zr3KvX9mBw2LdT5nYc8HfJ4sGa1PeU6oIy"
	truncated := "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("q7Zr3KvX", 8) + "\n-----END PRIVATE KEY-----"
	complete, err := json.Marshal(strings.TrimSpace(rsaPkcs8(t)))
	if err != nil {
		t.Fatal(err)
	}
	text := "GITHUB_TOKEN=" + githubToken + "\nJWT_SECRET=k3Jf9xQ2mZ7vB5nL\nKEY=\"" + truncated + "\"\nREAL=" + string(complete)
	findings := CheckSecrets(".env", text, nil)
	got := []string{}
	for _, finding := range findings {
		line, _ := finding.Get("line")
		got = append(got, fmt.Sprintf("%v %s", line, finding.String("confidence")))
	}
	if want := []string{"3 ", "6 confirmed", "1 confirmed", "2 "}; !slices.Equal(got, want) {
		t.Errorf("findings %q, want %q", got, want)
	}
}

func TestAPrivateKeyHeaderIsConfirmedOnlyOverPrivateKeyMaterial(t *testing.T) {
	checkInteger := randomBytes(t, 4)
	privateSection := slices.Concat(checkInteger, checkInteger, randomBytes(t, 24))
	publicKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encodedPublicKey, err := x509.MarshalPKIXPublicKey(publicKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct{ text, confidence string }{
		"openSsh":                     {openSSHKey(t, 1, privateSection), "confirmed"},
		"pgpSecretKey":                {pgpBlock(t, 5), "confirmed"},
		"encryptedPkcs8":              {encryptedPkcs8(t), "confirmed"},
		"publicKeyUnderPrivateHeader": {pemText("PRIVATE KEY", encodedPublicKey), ""},
		"openSshWithoutKeys":          {openSSHKey(t, 0, nil), ""},
		"openSshUnequalCheckIntegers": {openSSHKey(t, 1, slices.Concat(randomBytes(t, 8), randomBytes(t, 24))), ""},
		"pgpUserIdOnly":               {pgpBlock(t, 13), ""},
	} {
		if got := confidences(CheckSecrets("keys/server.pem", test.text, nil)); !slices.Equal(got, []string{test.confidence}) {
			t.Errorf("%s: confidence %q, want %q", name, got, test.confidence)
		}
	}
}

func TestOnlyTheNameBoundToAKeyBlockMarksItAsAPlaceholder(t *testing.T) {
	key, err := json.Marshal(strings.TrimSpace(rsaPkcs8(t)))
	if err != nil {
		t.Fatal(err)
	}
	for prefix, want := range map[string]string{
		"JSON.stringify({ stakeholder: 0, privateKey: ":     "confirmed",
		"JSON.stringify({ placeholder: 0, privateKey: ":     "confirmed",
		"JSON.stringify({ stakeholder: 0, keyPlaceholder: ": "",
		"JSON.stringify({ private_key_example: ":            "",
	} {
		if got := confidences(CheckSecrets("src/keys.ts", prefix+string(key)+" });", nil)); !slices.Equal(got, []string{want}) {
			t.Errorf("%s: confidence %q, want %q", prefix, got, want)
		}
	}
}

func TestKeyFilesNamedAsTestFixturesAndExcerpts(t *testing.T) {
	body := strings.Repeat("QUJD", 20)
	key := "-----BEGIN PRIVATE KEY-----\n" + body + "\n-----END PRIVATE KEY-----"
	for file, want := range map[string]string{"packages/e2e/test-keys.ts": "Test environment file.", "lib/insecurity.ts": ""} {
		findings := CheckSecrets(file, key, nil)
		if len(findings) == 0 || findings[0].String("contextualReason") != want {
			t.Errorf("%s: %v", file, findings)
		}
	}
	if findings := CheckSecrets("artifacts/cert/server.key", key, nil); len(findings) != 1 {
		t.Errorf("server.key: %v", findings)
	}
	excerpt := "KEY=\"-----BEGIN RSA PRIVATE KEY-----\n" + body
	if findings := CheckSecrets("page.mdx", excerpt+"...", nil); len(findings) != 0 {
		t.Errorf("excerpt: %v", findings)
	}
	if findings := CheckSecrets("page.mdx", excerpt+"\n-----END", nil); len(findings) != 1 {
		t.Errorf("complete body: %v", findings)
	}
}
