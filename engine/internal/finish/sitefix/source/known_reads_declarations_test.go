package source_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

// Rewriting the whole statement would drop a second declaration in it.
func TestKnownReadsFixRewritesAStatementOnlyWithOneDeclaration(t *testing.T) {
	for _, test := range []struct {
		extra   string
		offered bool
	}{
		{"", true},
		{", count = computeCount()", false},
	} {
		text := "const orders = await readOrders();\nconst users = await readUsers()" + test.extra + ";"
		project := sourcetest.NewProject(t, source.BuildersWith(source.Options{Cwd: t.TempDir()}), map[string]string{"service.ts": text})
		fix := project.Build(t, "known-reads-awaited-serially", "service.ts", "readUsers()")
		if (fix != nil) != test.offered {
			t.Errorf("%q: offered %v", test.extra, fix != nil)
		}
	}
}
