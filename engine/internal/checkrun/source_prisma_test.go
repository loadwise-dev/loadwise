package checkrun

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/changes"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

func TestPrisma8ChangedBuilder(t *testing.T) {
	const builder = "app/models.ts"
	const emitted = `{"formatVersion":1,"targetFamily":"sql","target":"postgres",
	"domain":{"namespaces":{"public":{"models":{"Post":{"storage":{"namespaceId":"public","table":"posts",
	"fields":{"authorId":{"column":"author_id"}}}}}}}},
	"storage":{"namespaces":{"public":{"entries":{"table":{"posts":{
	"columns":{"author_id":{"dataType":"pg/int4"}},
	"foreignKeys":[{"source":{"columns":["author_id"]},"target":{"tableName":"User","columns":["id"]}}]
	}}}}}}}`
	project := writeProject(t, map[string]string{
		"package.json":      "{}",
		"tsconfig.json":     "{}",
		"prisma.config.ts":  "export default definePrismaConfig({ orm: ormConfig({ contract: './app/models.ts' }) })",
		builder:             "Post: model('Post', {})",
		"app/contract.json": emitted,
	})
	context := &Context{Env: newEnv(project, nil), Plan: &plan.Plan{}, check: &lwconfig.CheckOptions{}}
	context.check.Values.Staged = true
	for _, changed := range []string{builder, "app/contract.ts", "other/models.ts", "app/contract.json", "app/other.prisma"} {
		context.Plan.ChangedLines = &plan.ChangedScope{Source: map[string][]changes.LineRange{
			system.FileKey(context.Env.Resolve(changed)): {{Start: 1, End: 1}},
		}}
		findings, skipped, err := context.prismaSchemaFindings(context.projectRoots([]string{"tsconfig.json"}))
		if err != nil || len(skipped) != 0 {
			t.Fatalf("%s: skipped %v, error %v", changed, skipped, err)
		}
		if changed == builder {
			if len(findings) != 1 || findings[0].File() != builder || findings[0].RuleID() != "index-missing-foreign-key" {
				t.Errorf("expected one foreign key finding on changed builder, got %v", findings)
			}
		} else if len(findings) > 0 {
			t.Errorf("%s: unexpected builder findings %v", changed, findings)
		}
	}
}

func TestNestedProjectMigrationFindings(t *testing.T) {
	const migration = `export class Rebuild {
  async up(runner) {
    await runner.query("CREATE TABLE temporary_items (owner int, label text, UNIQUE(owner,label))");
    await runner.query("DROP TABLE items");
    await runner.query("ALTER TABLE temporary_items RENAME TO items");
    await runner.query("CREATE INDEX by_owner ON items(owner); CREATE INDEX by_owner_copy ON items(owner)");
  }
}`
	project := writeProject(t, map[string]string{
		"package.json":               "{}",
		"configs/tsconfig.json":      "{}",
		"api/package.json":           "{}",
		"api/tsconfig.json":          "{}",
		"api/migration/rebuild.ts":   migration,
		"other/migration/rebuild.ts": migration,
	})
	context := &Context{Env: newEnv(project, nil), check: &lwconfig.CheckOptions{}}
	const root = "configs/tsconfig.json"
	const nested = "api/tsconfig.json"
	for _, projects := range [][]string{{nested}, {root}, {root, nested}, {nested, root}} {
		findings, skipped, err := context.prismaSchemaFindings(context.projectRoots(projects))
		if err != nil {
			t.Fatal(err)
		}
		if len(skipped) != 0 {
			t.Fatalf("unexpected skipped files: %v", skipped)
		}
		counts := make(map[string]int)
		for _, finding := range findings {
			if finding.Line() != 6 {
				t.Errorf("expected index from final table, got %s:%d", finding.File(), finding.Line())
			}
			counts[finding.File()]++
		}
		// Two distinct indexes on one line must survive, even in identical files.
		wantOther := 2
		if len(projects) == 1 && projects[0] == nested {
			wantOther = 0
		}
		if counts["api/migration/rebuild.ts"] != 2 || counts["other/migration/rebuild.ts"] != wantOther {
			t.Errorf("projects %v returned %v, want two reports per visible migration", projects, counts)
		}
	}
}
