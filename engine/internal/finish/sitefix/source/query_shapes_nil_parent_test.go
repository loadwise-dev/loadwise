package source

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestDrizzleIndexFixReturnsNilAtSourceFileRoot(t *testing.T) {
	const code = "const x = 1;\n"
	file := sitefix.NewFile("schema.ts", "/project/schema.ts", code, nil)
	finding := jsv.NewObject(
		jsv.Member{Key: "ruleId", Value: "index-redundant-prefix"},
		jsv.Member{Key: "file", Value: "schema.ts"},
		jsv.Member{Key: "line", Value: float64(1)},
		jsv.Member{Key: "column", Value: float64(1)},
	)
	if got := drizzleIndexFix(sitefix.Input{Finding: finding, File: file, Node: file.Source.AsNode()}); got != nil {
		t.Fatalf("drizzleIndexFix = %+v, want nil", got)
	}
}
