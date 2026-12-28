package scopedrizzle

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestSQLReadersAreLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { rawTokens(jsretest.Hostile("'\\")) })
	jsretest.FinishesSoon(t, func() { standardRawSql(jsretest.Hostile("#/*\n")) })
	jsretest.FinishesSoon(t, func() {
		text := jsretest.Hostile("? ")
		prefixes := newCommentFreePrefixes(text)
		for offset := 0; offset < len(text); offset += 2 {
			prefixes.endWithSet(offset)
		}
	})
	jsretest.FinishesSoon(t, func() {
		text := "/*" + jsretest.Hostile("? ")
		prefixes := newCommentFreePrefixes(text)
		for offset := 3; offset < len(text); offset += 2 {
			prefixes.endWithSet(offset)
		}
	})
}
