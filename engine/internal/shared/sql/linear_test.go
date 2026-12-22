package sql

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestSQLReadersAreLinear(t *testing.T) {
	jsretest.FinishesSoon(t, func() { SQLServerStatements(jsretest.Hostile("go ")) })
	jsretest.FinishesSoon(t, func() { SQLServerStatements(jsretest.Hostile("begin ")) })
	jsretest.FinishesSoon(t, func() { parseMysqlStatements(jsretest.Hostile(";'")) })
	jsretest.FinishesSoon(t, func() { parseMysqlStatements("delimiter " + jsretest.Hostile("a") + "b\n" + jsretest.Hostile("a")) })
	jsretest.FinishesSoon(t, func() {
		index := createPositionIndex(jsretest.Hostile("é x "))
		for offset := 0; offset < index.totalBytes; offset += 8 {
			index.byteToCharOffset(offset)
		}
	})
}
