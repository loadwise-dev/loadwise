package reportcontext

import (
	"regexp"
)

// Patterns of lib/shared/analysis/execution-context.ts. `\s` never appears in them, so the RE2 spelling is the same.
var (
	testFilePattern            = regexp.MustCompile(`(?i)[.-](?:i?(?:spec|test)|int-spec|test-d)\.[cm]?[jt]sx?$`)
	testDirectoryPattern       = regexp.MustCompile(`(?i)(?:^|/)(?:tests?|specs?|__tests__|integration-tests?|test-d|type-tests|dtslint)/`)
	testFixturePattern         = regexp.MustCompile(`(?i)(?:^|/)(?:fixtures?|__fixtures__|__mocks__|__stories__|stories)/`)
	testHelperDirectoryPattern = regexp.MustCompile(`(?i)(?:^|/)(?:(?:[\w-]+-)?(?:test-utils|evals?)|sandbox|evaluations?)/`)
	testHelperFilePattern      = regexp.MustCompile(`(?i)(?:^(?:vitest\.[^/]+\.setup|jest\.setup|playwright(?:-ct)?\.(?:config|setup))|(?:^|[._-])test[-_.]?(?:helpers?|utils?|setup|fixtures?))\.[cm]?[jt]sx?$`)
	e2eFilePattern             = regexp.MustCompile(`(?i)[.-](?:ie2e|e2e(?:-ee|-spec|-test)?|cy)\.[cm]?[jt]sx?$`)
	e2eDirectoryPattern        = regexp.MustCompile(`(?i)(?:^|/)(?:e2e|cypress|playwright)/`)

	vendoredMinified = regexp.MustCompile(`(?i)(?:(?:^|/)vendor/)|(?:[.-]min\.[cm]?js$)`)
)

// testPathKind is testPathKind of execution-context.ts: the kind of test a path relative to its project names, or "".
func testPathKind(file string) string {
	normalized := normalizeSlashes(file)
	name := baseName(normalized)
	switch {
	case testFixturePattern.MatchString(normalized):
		return "fixture"
	case testHelperDirectoryPattern.MatchString(normalized) || testHelperFilePattern.MatchString(name):
		return "helper"
	case e2eFilePattern.MatchString(name) || e2eDirectoryPattern.MatchString(normalized):
		return "e2e"
	case testFilePattern.MatchString(name):
		return "test-file"
	case testDirectoryPattern.MatchString(normalized):
		return "test-directory"
	}
	return ""
}

// isVendoredMinified is isVendoredMinified of execution-context.ts.
func isVendoredMinified(fileName string) bool {
	return vendoredMinified.MatchString(normalizeSlashes(fileName))
}
