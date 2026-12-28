package checkrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// test/shared/reporting/baseline-lines.test.ts.
func TestBaselineRowsKeepExactTokens(t *testing.T) {
	rows := []string{"const text = `start", "  middle", "end`;", "consume( /* keep */ value );", "const view = <div> spaced  text </div>;",
		"const split = <div>", "  spanning text", "</div>;", "/** note */", "export const next = 1;", "consume(last)   // trailing comment"}
	file := tspath.NormalizeSlashes(filepath.Join(t.TempDir(), "rows.tsx"))
	if err := os.WriteFile(file, []byte(strings.Join(rows, "\r\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	statement := func(tokens string) string { return baselineTokensPrefix + `[true,[` + tokens + `]]` }
	expected := map[float64]string{
		10: statement(`"export","const","next","=","1"`),
		8:  statement(`"<","/","div",">"`),
		5:  statement(`"const","view","=","<","div",">"," spaced  text ","<","/","div",">"`),
	}
	lines := []float64{10, 3, 8, 4, 2, 11, 5, 6, 1, 9, 7, 0, -1, 0.5, 12}
	findings := []*jsv.Object{}
	for _, line := range lines {
		finding := jsv.NewObject()
		finding.Set("ruleId", "rule")
		finding.Set("file", file)
		finding.Set("line", line)
		findings = append(findings, finding)
	}
	lookup := (&Context{}).normalizedBaselineLines(findings)
	for _, line := range lines {
		got, found := lookup(file, line)
		if want, ok := expected[line]; got != want || found != ok {
			t.Errorf("line %v: %q", line, got)
		}
	}
}
