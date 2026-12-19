// Port of lib/security/provider-credentials.ts.
//
// The one table of provider token formats, shared by the tracked-file scanner and the source-code
// scanner. Each entry has a fixed public `marker` (the token type, safe to show in a finding) and an
// ERE-safe `body` for the Git candidate scan.
// PostHog emits private keys with a base57 encoding of 35 bytes. Current production PyPI v2
// macaroons include the encoded location header and use a base64url body. OpenAI project keys and
// Anthropic keys are long base64url strings, so their length ranges are bounded to reject prose. Legacy
// OpenAI keys carry the base64 of "OpenAI" (T3BlbkFJ) at a fixed offset. A Twilio API key is SK and 32 hex
// digits of either case, a shape any hex digest can take, so it counts only with a Twilio word or account SID nearby.
package coreproject

import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// GoogleApiKeyLabel is googleApiKeyLabel.
const GoogleApiKeyLabel = "Google API key"

const (
	tokenBoundary        = "[A-Za-z0-9_-]"
	alphanumericBoundary = "[A-Za-z0-9]"
	nameBoundary         = "[A-Za-z0-9_]"
)

// providerFormat is the TS type ProviderFormat; an empty boundary is the default `tokenBoundary`.
type providerFormat struct {
	label  string
	marker string
	body   string
	// boundary is empty for the default.
	boundary string
	// Both scanners also reject sample-looking tokens of this format (see looksLikeSampleToken).
	strictSample bool
	// Required within contextLineRadius lines of the token, for formats whose body alone is too common.
	context *jsre.Regexp
	// The value names a credential but is not itself secret (a Twilio API key SID), so its format never confirms it.
	identifier bool
}

const contextLineRadius = 3

var twilioContext = jsre.MustCompile(`[Tt]wilio|TWILIO|(?<![A-Za-z0-9])AC[0-9a-fA-F]{32}(?![A-Za-z0-9])`, "")

var formats = []providerFormat{
	{label: "PostHog personal API key", marker: "phx_", body: "phx_[2-9A-HJ-NP-Za-km-z]{48,49}"},
	{label: "PostHog project secret key", marker: "phs_", body: "phs_[2-9A-HJ-NP-Za-km-z]{48,49}"},
	{
		label:  "PyPI API token",
		marker: "pypi-AgEIcHlwaS5vcmc",
		body:   "pypi-AgEIcHlwaS5vcmc[A-Za-z0-9_-]{48,}={0,2}",
	},
	{
		label:        "AWS access key id",
		marker:       "AKIA",
		body:         "AKIA[0-9A-Z]{16}",
		boundary:     alphanumericBoundary,
		strictSample: true,
	},
	{
		label:        "AWS temporary access key id",
		marker:       "ASIA",
		body:         "ASIA[0-9A-Z]{16}",
		boundary:     alphanumericBoundary,
		strictSample: true,
	},
	{
		label:        "GitHub token",
		marker:       "gh[pousr]_",
		body:         "gh[pousr]_[A-Za-z0-9]{36,}",
		boundary:     nameBoundary,
		strictSample: true,
	},
	{
		label:        "GitHub token",
		marker:       "github_pat_",
		body:         "github_pat_[A-Za-z0-9_]{22,}",
		boundary:     nameBoundary,
		strictSample: true,
	},
	{
		label:        "Slack token",
		marker:       "xox[baprs]-",
		body:         "xox[baprs]-[0-9A-Za-z-]{10,}",
		boundary:     alphanumericBoundary,
		strictSample: true,
	},
	{
		label:        "Stripe live secret key",
		marker:       "sk_live_",
		body:         "sk_live_[0-9A-Za-z]{24,}",
		boundary:     alphanumericBoundary,
		strictSample: true,
	},
	{
		label:        "Stripe restricted live key",
		marker:       "rk_live_",
		body:         "rk_live_[0-9A-Za-z]{24,}",
		boundary:     alphanumericBoundary,
		strictSample: true,
	},
	{label: GoogleApiKeyLabel, marker: "AIza", body: "AIza[0-9A-Za-z_-]{35}", strictSample: true},
	{label: "SendGrid API key", marker: "SG\\.", body: "SG\\.[A-Za-z0-9_-]{16,}\\.[A-Za-z0-9_-]{16,}"},
	{label: "GitLab personal access token", marker: "glpat-", body: "glpat-[A-Za-z0-9_-]{20,}"},
	{label: "Stripe webhook signing secret", marker: "whsec_", body: "whsec_[A-Za-z0-9]{16,}"},
	{label: "npm access token", marker: "npm_", body: "npm_[A-Za-z0-9]{36}"},
	{label: "OpenAI project API key", marker: "sk-proj-", body: "sk-proj-[A-Za-z0-9_-]{40,200}"},
	{label: "OpenAI API key", marker: "sk-", body: "sk-[A-Za-z0-9]{20}T3BlbkFJ[A-Za-z0-9]{20}"},
	{
		label:        "Twilio API key",
		marker:       "SK",
		body:         "SK[0-9a-fA-F]{32}",
		boundary:     alphanumericBoundary,
		strictSample: true,
		context:      twilioContext,
		identifier:   true,
	},
	{
		label:  "Anthropic API key",
		marker: "sk-ant-",
		body:   "sk-ant-(api|admin)[0-9]{2}-[A-Za-z0-9_-]{80,128}",
	},
}

var providerCredentialMarker = jsre.MustCompile(strings.Join(markersOf(formats), "|"), "")
var leadingMarker = jsre.MustCompile("^(?:"+providerCredentialMarker.String()+")", "")

func markersOf(table []providerFormat) []string {
	markers := make([]string, len(table))
	for index, format := range table {
		markers[index] = format.marker
	}
	return markers
}

// Words that mark a value as a template (`xoxb-TODO-REPLACE-WITH-BOT-TOKEN`) rather than a token.
// The short words (`todo`, `xxx`) must stand alone, or `xxx` must be a long filler run, because a random
// token body contains them by chance; the long words never occur by chance.
var templateWords = jsre.MustCompile(`placeholder|replace|insert|(?<![A-Za-z0-9])(?:todo|xxx)(?![A-Za-z0-9])|x{6}`, "i")
var repeatedProviderBody = jsre.MustCompile(`^([A-Za-z0-9_-]{2,16})\1{2,}={0,2}$`, "")

var placeholderFiller = jsre.MustCompile(`example|sample|dummy|fake|your|changeme|redacted`, "i")
var sampleFiller = jsre.MustCompile(`xxxx|0000|1234567|abcdef`, "i")
var repeatedAlphanumeric = jsre.MustCompile(`([A-Za-z0-9])\1{9}`, "")
var repeatedCharacter = jsre.MustCompile(`(.)\1{9}`, "")
var anyDigit = jsre.MustCompile(`\d`, "")

func withoutLeadingMarker(token string) string {
	return leadingMarker.Replace(token, func(*jsre.Match) string { return "" })
}

// An obvious placeholder of any format: a filler or template word, or a repeated run.
func isPlaceholderToken(token string) bool {
	return placeholderFiller.Test(token) ||
		repeatedAlphanumeric.Test(token) ||
		templateWords.Test(token) ||
		repeatedProviderBody.Test(withoutLeadingMarker(token))
}

// Sample tokens in docs and tests of a strict format: more filler, a long run of any character, or a
// digit-free body that reads like words. A random body lacks a digit often enough (a few percent for
// several formats) that a missing digit alone does not make a sample.
func looksLikeSampleToken(token string) bool {
	if sampleFiller.Test(token) || repeatedCharacter.Test(token) {
		return true
	}
	return !anyDigit.Test(token) && readsLikeWords(token)
}

// Random letters are about 19% vowels; English words are about twice that. Lower-case words joined by
// separators (`test-slack-token`) can fall short of that share, but a random mixed-case body of these
// lengths is almost never all lower case.
const wordLikeVowelShare = 0.35

var lowerCaseWords = jsre.MustCompile(`^[a-z_-]+$`, "")
var titleCaseWords = jsre.MustCompile(`^[A-Z][a-z]+(?:[-_][A-Z][a-z]+)+$`, "")

func readsLikeWords(token string) bool {
	letters := withoutLeadingMarker(token)
	if lowerCaseWords.Test(letters) || titleCaseWords.Test(letters) {
		return true
	}
	vowelCount := 0
	for _, character := range letters {
		if strings.ContainsRune("AEIOUaeiou", character) {
			vowelCount++
		}
	}
	return float64(vowelCount)/float64(tsx.UTF16Len(letters)) >= wordLikeVowelShare
}

// ProviderCredentialFormat is one element of providerCredentialFormats, the mapped table of provider token formats.
type ProviderCredentialFormat struct {
	Label string
	Body  string
	// Confirmable: only secret material is confirmed by its format alone.
	Confirmable   bool
	Pattern       *jsre.Regexp
	ExactPattern  *jsre.Regexp
	MarkerPattern *jsre.Regexp
	IsPlaceholder func(match string) bool
	// HasContext is called with `nearby` only for a format that needs context, so callers can build it lazily.
	HasContext func(nearby func() string) bool
}

var providerCredentialFormats = buildProviderCredentialFormats(formats)

func buildProviderCredentialFormats(table []providerFormat) []ProviderCredentialFormat {
	built := make([]ProviderCredentialFormat, len(table))
	for index, format := range table {
		boundary := format.boundary
		if boundary == "" {
			boundary = tokenBoundary
		}
		strictSample := format.strictSample
		context := format.context
		built[index] = ProviderCredentialFormat{
			Label:         format.label,
			Body:          format.body,
			Confirmable:   !format.identifier,
			Pattern:       jsre.MustCompile("(?<!"+boundary+")"+format.body+"(?!"+boundary+")", "g"),
			ExactPattern:  jsre.MustCompile("^(?:"+format.body+")$", ""),
			MarkerPattern: jsre.MustCompile("^(?:"+format.marker+")", ""),
			IsPlaceholder: func(match string) bool {
				return isPlaceholderToken(match) || (strictSample && looksLikeSampleToken(match))
			},
			// `nearby` is called only for a format that needs context, so callers can build it lazily.
			HasContext: func(nearby func() string) bool {
				return context == nil || context.Test(nearby())
			},
		}
	}
	return built
}

// ProviderCredentialFormats is providerCredentialFormats: a function because the table is built at load in TS.
func ProviderCredentialFormats() []ProviderCredentialFormat {
	return providerCredentialFormats
}

// ProviderCredentialMarker is providerCredentialMarker: a function because the pattern is built from the table.
func ProviderCredentialMarker() *jsre.Regexp {
	return providerCredentialMarker
}

// LinesAround is linesAround: the lines within the context radius of `lines[index]`, which a context-dependent
// format searches.
func LinesAround(lines []string, index int) string {
	start := min(max(0, index-contextLineRadius), len(lines))
	end := min(max(index+contextLineRadius+1, 0), len(lines))
	if start >= end {
		return ""
	}
	return strings.Join(lines[start:end], "\n")
}

// TextLinesAround is textLinesAround: the source lines within the context radius of line `line`, cut from `text` at
// its cached line starts (byte offsets, as the engine's line maps give them).
func TextLinesAround(text string, lineStarts []int, line int) string {
	start := 0
	if startLine := max(0, line-contextLineRadius); startLine < len(lineStarts) {
		start = lineStarts[startLine]
	}
	end := len(text)
	if endLine := line + contextLineRadius + 1; endLine >= 0 && endLine < len(lineStarts) {
		end = lineStarts[endLine]
	}
	start = min(max(start, 0), len(text))
	end = min(max(end, 0), len(text))
	if start >= end {
		return ""
	}
	return text[start:end]
}

// HasProviderCredential is hasProviderCredential. `nearby` gives the text around the token at `index` (a UTF-16
// offset) in `text` for formats that need context; nil stands for the default, only `text` itself. With
// `secretsOnly`, identifier formats that are never confirmed do not count.
func HasProviderCredential(text string, nearby func(token string, index int) string, secretsOnly bool) bool {
	if !providerCredentialMarker.Test(text) {
		return false
	}
	return slices.ContainsFunc(providerCredentialFormats, func(format ProviderCredentialFormat) bool {
		if secretsOnly && !format.Confirmable {
			return false
		}
		for _, match := range format.Pattern.All(text) {
			token := match.Groups[0]
			if format.IsPlaceholder(token) {
				continue
			}
			hasContext := format.HasContext(func() string {
				if nearby == nil {
					return text
				}
				return nearby(token, tsx.UTF16Offset(text, match.Index))
			})
			if hasContext {
				return true
			}
		}
		return false
	})
}

// ProviderTypeMarker is providerTypeMarker: the public type marker (for example "AKIA" or "ghp_") of a value that
// is, as a whole, a token of a known provider format. Any other value has no part that is safe to show. Nil stands
// for undefined.
func ProviderTypeMarker(value string) *string {
	for _, format := range providerCredentialFormats {
		if format.ExactPattern.Test(value) {
			marker := format.MarkerPattern.Exec(value)
			if marker == nil {
				return nil
			}
			text := marker.Groups[0]
			return &text
		}
	}
	return nil
}
