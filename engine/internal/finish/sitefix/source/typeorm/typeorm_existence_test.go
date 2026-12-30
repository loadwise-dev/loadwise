package typeorm

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestExistenceFixChecksBooleanBinding(t *testing.T) {
	message := jsv.Member{Key: "message", Value: "Use Repository.existsBy()"}
	for _, example := range []struct {
		name, setup, params, test string
		allow                     bool
	}{
		{"global", "", "", "Boolean(row)", true},
		{"unrelated", "function other(Boolean: unknown) {}", "", "Boolean(row)", true},
		{"parameter", "", "Boolean: (row: any) => string", "Boolean(row)", false},
		{"local", "const Boolean = (row: any) => row.title;", "", "Boolean(row)", false},
		{"negation", "", "Boolean: unknown", "!!row", true},
		{"comparison", "", "Boolean: unknown", "row != null", true},
	} {
		t.Run(example.name, func(t *testing.T) {
			source := "export {}; " + example.setup + " async function check(" + example.params +
				") { const row = await users.findOneBy({ id: 1 }); return " + example.test + "; }"
			project := sourcetest.NewProject(t, Builders(), map[string]string{"users.ts": source})
			result := project.Build(t, "typeorm-existence-materialization", "users.ts", "findOneBy", message)
			if (result != nil) != example.allow {
				t.Fatalf("existence rewrite available = %v, want %v", result != nil, example.allow)
			}
		})
	}
}
