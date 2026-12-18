package swallowed

import (
	"regexp"
	"strings"
)

// javaScriptWhitespace is the set of characters `\s` matches in a JavaScript regular expression. Go's `\s` is ASCII
// only and lacks \v, so every pattern below spells the class out.
const javaScriptWhitespace = `\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// javaScriptWhitespaceExceptNewline is `[^\S\n]`.
const javaScriptWhitespaceExceptNewline = `\t\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// javaScriptDot is what `.` matches in a JavaScript regular expression without the s flag: anything but a line
// terminator. Go's `.` only excludes \n.
const javaScriptDot = `[^\n\r\x{2028}\x{2029}]`

// caseFoldingOnlyInGo are the two characters Go's (?i) folds onto ASCII letters (U+017F onto s, U+212A onto k) and a
// JavaScript regular expression without the u flag does not.
var caseFoldingOnlyInGo = strings.NewReplacer("\u017f", "\ufffd", "\u212a", "\ufffd")

// javaScriptMatch is `pattern.test(text)` of the JavaScript regular expression the pattern was translated from. The
// patterns hold no character outside ASCII, so replacing the two characters changes no other outcome.
func javaScriptMatch(pattern *regexp.Regexp, text string) bool {
	if strings.Contains(text, "\u017f") || strings.Contains(text, "\u212a") {
		text = caseFoldingOnlyInGo.Replace(text)
	}
	return pattern.MatchString(text)
}
