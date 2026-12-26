package requestsequelize

import (
	"slices"
	"testing"
)

func TestDrizzleRelationalDeclarations(t *testing.T) {
	for _, sample := range []struct {
		path, owner string
		supported   bool
	}{
		{"query-builders/query", "Relations", true},
		{"async/query", "PgRelationalQueryBuilder", true},
		{"query-builders/other", "Relations", false},
		{"effect/query-builders/query", "Relations", false},
	} {
		t.Run(sample.path, func(t *testing.T) {
			module := "drizzle-orm/pg-core/" + sample.path
			got := drizzleReports(t, map[string]string{
				"main.ts": `import type {` + sample.owner + ` as Builder} from "` + module + `";
					async function load(users: Builder, ids: number[]) {
						for (const id of ids) await users.findFirst({id});
					}`,
				"node_modules/" + module + ".d.ts": "export class " + sample.owner + " { findFirst(options: object): Promise<unknown>; }",
			})
			var want []string
			if sample.supported {
				want = []string{"drizzle-query-in-loop findFirst"}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("reports = %v, want %v", got, want)
			}
		})
	}
}
