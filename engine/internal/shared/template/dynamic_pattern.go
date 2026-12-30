package template

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/regexutil"
	"regexp"
)

const maxPatternBytes = 1024

var patterns = regexutil.NewCache(maxPatternBytes)

// DynamicPattern reuses expressions assembled from quoted identifiers. Do not modify the result.
func DynamicPattern(pattern string) *regexp.Regexp {
	return patterns.MustCompile(pattern)
}
