package coreproject

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

// base64 of a PKCS#8 Ed25519 key made of zero bytes.
const emptySeedKey = "MC4CAQAwBQYDK2VwBCIEIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func TestManyBeginLinesAreReadInLinearTime(t *testing.T) {
	const begin = "-----BEGIN PRIVATE KEY-----\n"
	jsretest.FinishesSoon(t, func() {
		if HasCompletePrivateKey(strings.Repeat(begin, 100_000)) {
			t.Error("a begin line alone is taken for a key")
		}
	})
}

func TestKeyBodyIsReadUpToItsLimit(t *testing.T) {
	block := func(padding string) string {
		return "-----BEGIN PRIVATE KEY-----\n" + emptySeedKey + padding + "\n-----END PRIVATE KEY-----"
	}
	// U+3000 is a space of three bytes, the most a character of the body limit takes.
	filling := blockBodyLimit - len(emptySeedKey) - len("\n\n")
	if !HasCompletePrivateKey(block(strings.Repeat("\u3000", filling))) {
		t.Error("a body at the limit is not read")
	}
	if HasCompletePrivateKey(block(strings.Repeat("\u3000", filling+1))) {
		t.Error("a body over the limit is read")
	}
}
