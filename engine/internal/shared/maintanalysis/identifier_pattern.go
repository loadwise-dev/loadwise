package maintanalysis

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/regexutil"
	"regexp"
)

const maxPatternBytes = 512

var patterns = regexutil.NewCache(maxPatternBytes)

// IdentifierPattern reuses expressions assembled from quoted identifiers. Do not modify the result.
func IdentifierPattern(pattern string) *regexp.Regexp {
	return patterns.MustCompile(pattern)
}
