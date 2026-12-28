package taintcall

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

func TestIsHttpUrlWithHost(t *testing.T) {
	cases := map[string]bool{
		"http://example.com":           true,
		"https://example.com:8080/a?b": true,
		"HTTPS://Example.com":          true,
		"http://user:pw@example.com":   true,
		"http://[::1]:80/":             true,
		"http:example.com":             true,
		"http://":                      false,
		"http:///path":                 true,
		"ftp://example.com":            false,
		"/relative/path":               false,
		"example.com":                  false,
		"http://example.com:99999":     false,
		"http://example.com:abc":       false,
		"http://[]":                    false,
		"":                             false,
	}
	for text, want := range cases {
		if got := isHttpUrlWithHost(text); got != want {
			t.Errorf("isHttpUrlWithHost(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestValidPort(t *testing.T) {
	cases := map[string]bool{"": true, "0": true, "00080": true, "65535": true, "65536": false, "x": false, "999999999999": false}
	for port, want := range cases {
		if got := validPort(port); got != want {
			t.Errorf("validPort(%q) = %v, want %v", port, got, want)
		}
	}
}

func TestAsciiDigitsOnly(t *testing.T) {
	cases := map[string]bool{"": false, "0": true, "123": true, "12a": false, "-1": false, "\u0663": false}
	for text, want := range cases {
		if got := jskit.IsASCIIDigits(text); got != want {
			t.Errorf("jskit.IsASCIIDigits(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestOptionalName(t *testing.T) {
	if optionalName("x", false) != nil {
		t.Fatal("expected nil for an undefined name")
	}
	if name := optionalName("x", true); name == nil || *name != "x" {
		t.Fatal("expected the name")
	}
}

func TestOwnLookupIgnoresMissingKeys(t *testing.T) {
	record := map[string]int{"a": 1}
	if value, ok := OwnLookup(record, "a"); !ok || value != 1 {
		t.Fatalf("OwnLookup(a) = %v, %v", value, ok)
	}
	if _, ok := OwnLookup(record, "constructor"); ok {
		t.Fatal("a prototype key must not be found")
	}
}
