// Port of lib/security/taint/url-concatenation.ts.
package taintpath

import (
	"strings"
	"unicode/utf8"

	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
)

// Where a value appended to fixed URL text can land, shared by the redirect and request-forgery
// rules. Modelled on CodeQL's UrlConcatenation.qll: text before the appended value that already
// reaches a path, query or fragment keeps the value from choosing the host.

// AppendedUrlPart is the part of a URL a value appended after some fixed text can still choose.
type AppendedUrlPart string

const (
	appendedUrlPartPath  AppendedUrlPart = "path"
	appendedUrlPartHost  AppendedUrlPart = "host"
	appendedUrlPartWhole AppendedUrlPart = "whole"
)

// A scheme and a complete host followed by a path, query or fragment: the rest cannot change the
// host.
var fixedOrigin = jsre.MustCompile(`^[a-z][a-z\d+.-]*:\/\/[^/?#\\]+[/?#]`, "i")

// A relative reference whose first path segment is literal: `./callback?`, `original/`,
// `../login#`. With no colon before the first separator it is not a scheme, so it resolves against
// the current URL and the rest cannot choose a host. Leading whitespace is stripped by the URL
// parser, so it could hide a `//`.
var relativeReference = jsre.MustCompile(`^[^:/\\?#\s][^:/\\?#]*[/?#]`, "")

// Everything after the first `?` or `#` is query or fragment, whatever came before it.
func queryOrFragment(text string) bool {
	return strings.ContainsAny(text, "?#")
}

// A scheme, possibly with a partial host: the rest still chooses the host.
var openHost = jsre.MustCompile(`^[a-z][a-z\d+.-]*:\/\/[^/?#]*$`, "i")

// Character codes below the space: URL parsing strips them at the start and removes tabs and line
// breaks anywhere, so `\x01//evil.example` and `/\t/evil.example` still name a host.
const firstPrintableCharCode = 0x20

// startsWithFixedOrigin: `https://host/`, `https://host?`: a scheme and a complete host, so the host is fixed.
func startsWithFixedOrigin(text string) bool {
	return fixedOrigin.Test(text)
}

// BeginsLocalPath: `/path`: a path on the current origin, not `//host` or `/\host`, which browsers read alike.
func BeginsLocalPath(text string) bool {
	if !strings.HasPrefix(text, "/") {
		return false
	}
	// text.charCodeAt(1) is NaN past the end, which fails the comparison.
	second, width := utf8.DecodeRuneInString(text[1:])
	if width == 0 {
		return false
	}
	return second >= firstPrintableCharCode && second != '/' && second != '\\'
}

// FixesUrlHost reports whether literal text at the start of a URL already fixes its host, so anything appended to it
// can change at most the path, query or fragment.
func FixesUrlHost(text string) bool {
	if startsWithStrippedCharacter(text) {
		return false
	}
	return fixedOrigin.Test(text) || BeginsLocalPath(text) || relativeReference.Test(text) || queryOrFragment(text)
}

// A leading control character or space is stripped before parsing, so the text after it decides.
func startsWithStrippedCharacter(text string) bool {
	return len(text) > 0 && text[0] <= firstPrintableCharCode
}

// appendedUrlPart is the part of a URL a value appended after `prefix` can choose. `textAfterBase` is the literal text
// since the last clean runtime piece (env, config, `req.protocol`), or nil when every piece so far is
// literal.
func appendedUrlPart(prefix string, textAfterBase *string) AppendedUrlPart {
	if FixesUrlHost(prefix) {
		return appendedUrlPartPath
	}
	if textAfterBase != nil && fixesHostAfterBase(*textAfterBase) {
		return appendedUrlPartPath
	}
	if openHost.Test(prefix) {
		return appendedUrlPartHost
	}
	return appendedUrlPartWhole
}

// After a base whose value is unknown, a slash starts its path and a `?` or `#` its query or
// fragment: `${origin}/files/`, `${base}?next=`.
func fixesHostAfterBase(text string) bool {
	return text == "/" || BeginsLocalPath(text) || queryOrFragment(text)
}
