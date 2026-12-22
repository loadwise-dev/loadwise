package rel

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

// Cases of test/reliability/crlf-line-split-fix.test.ts.
func crlfFixOnLineTwo(t *testing.T, source string, column float64) *sitefix.Result {
	t.Helper()
	project := sourcetest.NewProject(t, Builders(), map[string]string{"read.ts": source})
	return project.Build(t, "crlf-unsafe-line-split", "read.ts", "input.split",
		jsv.Member{Key: "line", Value: 2.0}, jsv.Member{Key: "column", Value: column})
}

func TestTheDelimiterFixDeclinesAssignedLinesThatAreJoinedLater(t *testing.T) {
	const assigned = "let lines: string[];\nlines = input.split('\\n');\n"
	if fix := crlfFixOnLineTwo(t, assigned+"lines.join('\\n');\n", 9); fix != nil {
		t.Errorf("fix for joined lines = %+v", fix)
	}
	if fix := crlfFixOnLineTwo(t, assigned+"lines.includes('\\n');\n", 9); fix == nil || !fix.RequiresReview {
		t.Errorf("fix for lines only read = %+v", fix)
	}
}

func TestTheDelimiterFixDeclinesTwoSplitsAtOnePosition(t *testing.T) {
	source := "declare const input: { split(value: string): string };\ninput.split('\\n').split('\\n');\n"
	if fix := crlfFixOnLineTwo(t, source, 1); fix != nil {
		t.Errorf("fix = %+v", fix)
	}
}
