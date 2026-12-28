package source_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
)

func TestDrizzleIndexFixMatchesProjectWorkflow(t *testing.T) {
	const rule = "index-redundant-prefix"
	const lookup = "index('by_email').on(t.email)"
	const constraint = "unique('uq_email').on(t.email)"
	builder := source.BuildersWith(source.Options{Cwd: "/project"})[rule]
	for _, separator := range []string{", ", ",\n  "} {
		code := "pgTable('users', {}, t => [\n  " + constraint + separator + lookup + ",\n]);"
		file := sitefix.NewFile("schema.ts", "/project/schema.ts", code, nil)
		find := func(target string, mode any) *sitefix.Result {
			offset := strings.Index(code, target)
			finding := jsv.NewObject()
			finding.Set("ruleId", rule)
			if mode != nil {
				finding.SetSymbol("drizzleIndexFix", mode)
			}
			return builder(sitefix.Input{Finding: finding, Node: sitefix.NodeAt(file, offset), File: file, Offset: offset})
		}
		for _, example := range []struct {
			mode any
			want string
		}{{nil, "drizzle-kit generate"}, {"review", "project's database"}} {
			result := find(lookup, example.mode)
			if result == nil || !strings.Contains(result.Note, example.want) {
				t.Errorf("mode %v: expected note containing %q, got %+v", example.mode, example.want, result)
				continue
			}
			after := sitefix.ApplyEdits(code, result.Edits)
			if !strings.Contains(after, constraint) || strings.Contains(after, lookup) {
				t.Errorf("incorrect index edit: %s", after)
			}
		}
		if fix := find(constraint, "review"); fix != nil {
			t.Errorf("unexpected constraint edit: %+v", fix)
		}
		if fix := find(lookup, "constraint"); fix != nil {
			t.Errorf("unexpected aliased constraint edit: %+v", fix)
		}
	}
}
