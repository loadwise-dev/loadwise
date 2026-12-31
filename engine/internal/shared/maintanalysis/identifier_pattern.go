package maintanalysis

import (
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/regexutil"
)

const maxPatternBytes = 512

var patterns = regexutil.NewCache(maxPatternBytes)

// IdentifierPattern reuses expressions assembled from quoted identifiers. Do not modify the result.
func IdentifierPattern(pattern string) *regexp.Compiled {
	return patterns.MustCompile(pattern)
}
