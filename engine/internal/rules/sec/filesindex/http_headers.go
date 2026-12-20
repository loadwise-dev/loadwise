// Port of lib/security/files/http-headers.ts.
package filesindex

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

const (
	corsRule         = "config-cors-credentials-any-origin"
	unsafeHeaderRule = "config-unsafe-security-header"
)

var (
	headerWhitespace      = jsre.MustCompile(`\s+`, "")
	singleWhitespace      = jsre.MustCompile(`\s`, "")
	frameAncestorsPattern = jsre.MustCompile(`(?:^|;)\s*frame-ancestors\b`, "i")
)

// ConfiguredHeader is a response header a file explicitly sets.
type ConfiguredHeader struct {
	Name  string
	Value string
	Line  int
	// Column is nil when undefined.
	Column *int
}

func headersNamed(headers []ConfiguredHeader, name string) []ConfiguredHeader {
	named := []ConfiguredHeader{}
	for _, header := range headers {
		if jskit.ToLowerCase(header.Name) == name {
			named = append(named, header)
		}
	}
	return named
}

// scriptSourceAllowsEval: script-src governs eval; default-src applies only when the policy has no script-src.
func scriptSourceAllowsEval(policy string) bool {
	directives := map[string][]string{}
	for _, directive := range strings.Split(policy, ";") {
		parts := headerWhitespace.Split(jskit.Trim(directive))
		name := parts[0]
		if _, seen := directives[jskit.ToLowerCase(name)]; name != "" && !seen {
			directives[jskit.ToLowerCase(name)] = parts[1:]
		}
	}
	sources, found := directives["script-src"]
	if !found {
		sources = directives["default-src"]
	}
	for _, source := range sources {
		if jskit.ToLowerCase(source) == "'unsafe-eval'" {
			return true
		}
	}
	return false
}

// headerPosition is `at` of http-headers.ts: the line, and the column when the header has one.
func headerPosition(finding *rule.Finding, header ConfiguredHeader) *rule.Finding {
	finding.Set("line", header.Line)
	if header.Column != nil {
		finding.Set("column", *header.Column)
	}
	return finding
}

// CheckConfiguredHeaders is checkConfiguredHeaders of http-headers.ts. isReflectedOrigin is nil when undefined.
func CheckConfiguredHeaders(headers []ConfiguredHeader, isReflectedOrigin func(value string) bool) []model.FileFinding {
	findings := []model.FileFinding{}
	allowsCredentials := false
	for _, header := range headersNamed(headers, "access-control-allow-credentials") {
		if jskit.ToLowerCase(jskit.Trim(header.Value)) == "true" {
			allowsCredentials = true
			break
		}
	}
	origins := []ConfiguredHeader{}
	if allowsCredentials {
		origins = headersNamed(headers, "access-control-allow-origin")
	}
	for _, origin := range origins {
		value := jskit.Trim(origin.Value)
		if value == "*" {
			finding := headerPosition(rule.EmptyFinding().Set("ruleId", corsRule), origin)
			finding.Set("message", "Access-Control-Allow-Origin: * is sent with Access-Control-Allow-Credentials: true. Browsers reject this pair, and echoing the request Origin to make it work would let any site read credentialed responses. List the trusted origins instead.")
			findings = append(findings, finding)
		} else if isReflectedOrigin != nil && isReflectedOrigin(value) {
			finding := headerPosition(rule.EmptyFinding().Set("ruleId", corsRule), origin)
			finding.Set("message", "Access-Control-Allow-Origin echoes the request origin ("+value+") with Access-Control-Allow-Credentials: true, so any site can read credentialed responses. Allow only listed origins, for example through a map.")
			findings = append(findings, finding)
		}
	}
	hasFrameAncestors := false
	for _, header := range headersNamed(headers, "content-security-policy") {
		if frameAncestorsPattern.Test(header.Value) {
			hasFrameAncestors = true
			break
		}
	}
	for _, frame := range headersNamed(headers, "x-frame-options") {
		value := jskit.ToUpperCase(jskit.Trim(frame.Value))
		ignored := value == "ALLOWALL" || (strings.HasPrefix(value, "ALLOW-FROM") && !hasFrameAncestors)
		if !ignored {
			continue
		}
		finding := headerPosition(rule.EmptyFinding().Set("ruleId", unsafeHeaderRule), frame)
		finding.Set("message", "X-Frame-Options is set to "+singleWhitespace.Split(value)[0]+", which browsers ignore, so the page has no framing protection. Use DENY, SAMEORIGIN or a CSP frame-ancestors directive.")
		findings = append(findings, finding)
	}
	for _, policy := range headersNamed(headers, "content-security-policy") {
		if !scriptSourceAllowsEval(policy.Value) {
			continue
		}
		finding := headerPosition(rule.EmptyFinding().Set("ruleId", unsafeHeaderRule), policy)
		finding.Set("message", "The Content-Security-Policy allows 'unsafe-eval' for scripts, so injected text can still run through eval, new Function or string timers. Remove it unless a dependency requires it.")
		findings = append(findings, finding)
	}
	return findings
}
