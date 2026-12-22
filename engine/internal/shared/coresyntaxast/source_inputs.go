// Port of lib/performance/analysis/source-inputs.ts.
package coresyntaxast

import (
	"regexp"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Both patterns use no \s \w \b `.` or lookaround, so Go's regexp matches as JavaScript does. The `i` flag is spelled
// out as ASCII classes: Go's (?i) also folds U+017F and U+212A onto `s` and `k`, which JavaScript's does not.
var (
	sourceInputPattern = regexp.MustCompile(`\.[cCmM]?[jJtT][sS][xX]?$`)
	declarationFile    = regexp.MustCompile(`\.[dD]\.[cCmM]?[tT][sS]$`)
)

// IsSourceInput is isSourceInput of source-inputs.ts.
func IsSourceInput(filename string) bool {
	return sourceInputPattern.MatchString(filename) && !declarationFile.MatchString(filename)
}

// CompareFindings is compareFindings of source-inputs.ts.
func CompareFindings(left *rule.Finding, right *rule.Finding) int {
	if byFile := jskit.LocaleCompare(left.File(), right.File()); byFile != 0 {
		return byFile
	}
	if byLine := left.Line() - right.Line(); byLine != 0 {
		return byLine
	}
	if byColumn := left.Column() - right.Column(); byColumn != 0 {
		return byColumn
	}
	return jskit.LocaleCompare(left.RuleID(), right.RuleID())
}

// MergeFinding: a shared source can be a test callback under one config and a request handler under another.
func MergeFinding(byKey *jskit.Map[string, *rule.Finding], key string, finding *rule.Finding) {
	existing, found := byKey.Get(key)
	if !found {
		byKey.Set(key, finding)
		return
	}
	existingReason := existing.String("contextualReason")
	findingReason := finding.String("contextualReason")
	if existingReason != "" && (findingReason == "" || jskit.CompareStrings(findingReason, existingReason) < 0) {
		byKey.Set(key, finding)
	}
}

// IsInScope is isInScope of source-inputs.ts; an empty scope is the missing scope.
func IsInScope(scope string, filename string) bool {
	return scope == "" || system.IsPathInsideOrEqual(scope, filename)
}
