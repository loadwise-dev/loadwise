package perfanalysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestPackageTypeCheckerUnresolvedClient(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"main.ts": `import { Pool } from "pg";
const pool = new Pool();
const typed = new Pool() as { query(): void };
use(pool, pool as any, typed as any);`,
	})
	file := project.File(t, "main.ts")
	check := CreatePackageTypeChecker(project.FS, project.Checker)
	statements := file.Statements.Nodes
	call := statements[len(statements)-1].Expression()
	arguments := call.AsCallExpression().Arguments.Nodes
	for index, expected := range []bool{true, true, false} {
		argument := arguments[index]
		if check(argument, []string{"other"}, nil) {
			t.Errorf("unexpected package for %s", testprogram.Text(file, argument))
		}
		if check(argument, []string{"pg"}, []string{"Client"}) {
			t.Errorf("unexpected Client for %s", testprogram.Text(file, argument))
		}
		if got := check(argument, []string{"pg"}, []string{"Pool"}); got != expected {
			t.Errorf("Pool for %s = %v, want %v", testprogram.Text(file, argument), got, expected)
		}
		if check(argument, []string{"pg"}, []string{}) || check(argument, []string{"pg"}, nil) != expected {
			t.Errorf("empty or unrestricted type-name filter failed for %s", testprogram.Text(file, argument))
		}
	}
	if !check(arguments[0], []string{"pg"}, nil) {
		t.Error("revisiting the first node lost its source identity")
	}
}

// One fresh package checker per pass over distinct nodes in a prepared file.
// Compare a single probe with the client-then-builder pattern on each receiver.
func BenchmarkPackageTypeProbes(b *testing.B) {
	const receivers = 32
	for _, sample := range []struct {
		name, value string
		paired      bool
		want        int
	}{
		{"typed", "typed", false, 0},
		{"typedPair", "typed", true, 0},
		{"unresolved", "pool", false, 0},
		{"unresolvedPair", "pool", true, receivers},
		{"missingPair", "missing", true, 0},
		{"castPair", "typed as any", true, 0},
	} {
		b.Run(sample.name, func(b *testing.B) {
			project := testprogram.New(b, map[string]string{
				"main.ts": `import { Pool } from "pg";
					const pool = new Pool();
					const typed = pool as { query(): void };
					declare const missing: any;
					use(` + strings.Repeat(sample.value+",", receivers) + ");",
			})
			statements := project.File(b, "main.ts").Statements.Nodes
			nodes := statements[len(statements)-1].Expression().AsCallExpression().Arguments.Nodes
			packages, first, second := []string{"pg"}, []string{"Client"}, []string{"Pool"}
			b.ReportAllocs()
			for b.Loop() {
				check := CreatePackageTypeChecker(project.FS, project.Checker)
				hits := 0
				for _, node := range nodes {
					if check(node, packages, first) || sample.paired && check(node, packages, second) {
						hits++
					}
				}
				if hits != sample.want {
					b.Fatalf("got %d hits, want %d", hits, sample.want)
				}
			}
		})
	}
}
