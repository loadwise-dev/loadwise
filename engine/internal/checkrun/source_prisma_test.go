package checkrun

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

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
		findings, err := context.prismaSchemaFindings(projects)
		if err != nil {
			t.Fatal(err)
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
