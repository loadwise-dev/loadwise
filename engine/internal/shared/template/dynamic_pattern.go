package template

import (
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/regexutil"
)

const maxPatternBytes = 1024

var patterns = regexutil.NewCache(maxPatternBytes)

// DynamicPattern reuses expressions assembled from quoted identifiers. Do not modify the result.
func DynamicPattern(pattern string) *regexp.Compiled {
	return patterns.MustCompile(pattern)
}
