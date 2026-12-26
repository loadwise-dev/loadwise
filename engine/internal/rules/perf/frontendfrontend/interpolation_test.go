package frontendfrontend

import (
	"slices"
	"strings"
	"testing"
)

func TestInterpolationExpressionsKeepNeighboursAndStopAtAnUnfinishedTail(t *testing.T) {
	got := InterpolationExpressions("{{first}}{{ second\n}}" + strings.Repeat("{{", 10_000))
	if !slices.Equal(got, []string{"first", " second\n"}) {
		t.Errorf("%q", got)
	}
}
