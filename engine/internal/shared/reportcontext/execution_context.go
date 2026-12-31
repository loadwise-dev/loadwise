package reportcontext

import (
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// Patterns for test and vendored paths. `\s` never appears in them, so the RE2 spelling is the same.
var (
	testFilePattern            = regexp.MustCompile(`(?i)(?:[.-](?:i?(?:spec|test)|int-spec|test-d)|\.(?:client|server|unit|integration|browser|node|dom|component|visual)(?:test|spec))\.[cm]?[jt]sx?$`)
	testDirectoryPattern       = regexp.MustCompile(`(?i)(?:^|/)(?:tests?|specs?|__tests__|integration-tests?|test-d|type-tests|dtslint|test[-_]projects?|(?:[\w-]+-)?(?:acceptance|deploy|emulator|end-to-end|integration|regression|smoke|unit)-tests)/|(?:^|/)scripts/(?:[^/]+/)*?[\w-]+-tests/`)
	testFixturePattern         = regexp.MustCompile(`(?i)(?:^|/)(?:fixtures?|__fixtures__|__mocks__|__stories__|stories)/`)
	testHelperDirectoryPattern = regexp.MustCompile(`(?i)(?:^|/)(?:(?:[\w-]+-)?(?:test-utils|evals?)|sandbox|evaluations?)/`)
	testHelperFilePattern      = regexp.MustCompile(`(?i)(?:^(?:vitest\.[^/]+\.setup|jest\.setup|playwright(?:-ct)?\.(?:config|setup))|(?:^|[._-])test[-_.]?(?:helpers?|utils?|setup|fixtures?))\.[cm]?[jt]sx?$`)
	e2eFilePattern             = regexp.MustCompile(`(?i)(?:[.-](?:ie2e|e2e(?:-ee|-spec|-test)?|cy)|\.[\w-]+e2e)\.[cm]?[jt]sx?$`)
	e2eDirectoryPattern        = regexp.MustCompile(`(?i)(?:^|/)(?:e2e(?:_tests?|-tests)?|__e2e__|cypress|playwright)/`)

	// The DefinitelyTyped layout: a package's type tests sit beside its declarations.
	typeTestFile = regexp.MustCompile(`(?i)(?:^|/)types/tests\.ts$`)

	vendoredMinified = regexp.MustCompile(`(?i)(?:(?:^|/)vendor/)|(?:(?:[.-]min|\.dart)\.[cm]?js$)`)
)

// testPathKind names the kind of test a path relative to its project is, or "".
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
	case testFilePattern.MatchString(name) || typeTestFile.MatchString(normalized):
		return "test-file"
	case testDirectoryPattern.MatchString(normalized):
		return "test-directory"
	}
	return ""
}

func isVendoredMinified(fileName string) bool {
	return vendoredMinified.MatchString(normalizeSlashes(fileName))
}
