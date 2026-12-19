// Port of lib/security/exposure/react-version.ts.
//
// Whether JSX in a file renders `javascript:` URLs as written. React 19 replaces them in `href`,
// `xlinkHref`, `src`, `action` and `formAction` itself; React 18 and older only warn, and Preact
// never checks. The answer comes from the nearest package.json that declares react-dom, react or
// preact; when no version can be read the answer is no, so the rule stays silent rather than guess.
package authcryptoplaintext

import (
	"math"
	"strings"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
)

const firstSanitizingReactMajor = 19

// `^18.2.0`, `~18`, `>=18`, `>18.1`, `<19`, `18.x`, `=18.3.1`: an operator and the major it names.
var comparator = jsre.MustCompile(`^(<=?|>=?|[=^~])?v?(\d+)(?:\.(?:\d+|[xX*])){0,2}(?:[-+][\w.-]*)?$`, "")
var upperBoundOperators = map[string]bool{"<": true, "<=": true}

var rangeStartSeparator = jsre.MustCompile(`\s-\s`, "")
var spacedOperator = jsre.MustCompile(`([<>=^~])\s+(?=v?\d)`, "g")
var whitespaceRun = jsre.MustCompile(`\s+`, "")

// alternativeMinimumMajor is the lowest major one `||` alternative allows. Space-separated comparators all apply, so
// the highest lower bound wins: `>=18 >=19` allows no React 18. In `18 - 19` only the start bounds it. ok is false
// where the TypeScript returns undefined.
func alternativeMinimumMajor(alternative string) (minimum float64, ok bool) {
	start := rangeStartSeparator.Split(jskit.Trim(alternative))[0]
	comparators := whitespaceRun.Split(spacedOperator.Replace(jskit.TrimEnd(start), func(match *jsre.Match) string {
		operator, _ := match.Group(1)
		return operator
	}))
	for _, candidate := range comparators {
		match := comparator.Exec(candidate)
		if match == nil {
			return 0, false
		}
		operator, _ := match.Group(1)
		major, _ := match.Group(2)
		if !upperBoundOperators[operator] {
			number, _ := jskit.ToNumber(major)
			minimum = math.Max(minimum, number)
		}
	}
	return minimum, true
}

// minimumMajor is the lowest major any alternative allows; ok is false for tags, `*`, workspace or catalog links.
func minimumMajor(rangeText string) (major float64, ok bool) {
	major = math.Inf(1)
	for _, alternative := range strings.Split(rangeText, "||") {
		alternativeMajor, defined := alternativeMinimumMajor(alternative)
		if !defined {
			return 0, false
		}
		major = math.Min(major, alternativeMajor)
	}
	return major, true
}

// manifestAnswer: defined is false when this manifest declares none of the renderers.
func manifestAnswer(manifest secexposure.Manifest, _ string) (answer bool, defined bool) {
	reactRange, declared := secexposure.DeclaredRange(manifest, "react-dom")
	if !declared {
		reactRange, declared = secexposure.DeclaredRange(manifest, "react")
	}
	if declared {
		major, known := minimumMajor(reactRange)
		return known && major < firstSanitizingReactMajor, true
	}
	if _, preactDeclared := secexposure.DeclaredRange(manifest, "preact"); preactDeclared {
		return true, true
	}
	return false, false
}

// RendersJavaScriptUrls reads package.json files (nearestManifestAnswer), hence the leading file system.
func RendersJavaScriptUrls(fileSystem vfs.FS, fileName string) bool {
	return secexposure.NearestManifestAnswer(fileSystem, fileName, manifestAnswer)
}
