package migrations

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestPrismaPlanSelectedBySource(t *testing.T) {
	const root = "/p"
	const directory = root + "/migrations/app/20261223T1742_users/"
	const source = directory + "migration.ts"
	const plan = directory + "ops.json"
	const ordinary = root + "/migrations/general/migration.ts"
	fs := vfstest.FromMap(map[string]string{
		source:                      "class M { get operations(){ return [this.dropTable({table:'users'})] } }",
		plan:                        `[{"id":"table.users","target":{"id":"sqlite"},"execute":[{"sql":"DROP TABLE users"}]}]`,
		directory + "unrelated.sql": "DROP TABLE extra;",
		root + "/migrations/app/20261223T1743_other/ops.json": "invalid",
		ordinary:                              "export function up() {}",
		root + "/migrations/general/ops.json": "invalid",
	}, false)
	for _, targets := range [][]string{{source}, {source, plan}, {plan}} {
		discovery, err := CollectPaths(fs, root, targets, targets, "")
		if err != nil {
			t.Fatal(err)
		}
		loaded, skipped, err := LoadMigrations(fs, discovery.Files, root, targets)
		if err != nil || len(skipped) > 0 || len(loaded) != 1 || loaded[0].Path != plan || loaded[0].SourcePath != source {
			t.Fatalf("selected %v: loaded %v, skipped %v, err %v", targets, loaded, skipped, err)
		}
		findings, _, err := CheckMigrations(loaded, nil)
		if err != nil || len(findings) != 1 || findings[0].File() != source[len(root)+1:] || findings[0].RuleID() != "migration-breaking-drop" {
			t.Fatalf("expected one drop at the matching source, got %v, err %v", ruleIDs(findings), err)
		}
	}
	files, err := CollectPaths(fs, root, []string{ordinary}, []string{ordinary}, "sqlite")
	if err != nil || len(files.Files) != 1 || files.Files[0].Path != ordinary {
		t.Fatalf("unrelated migration.ts selected a plan: %v, err %v", files.Files, err)
	}
}

func TestPrismaPlanOrderWithinMinute(t *testing.T) {
	const root = "/p"
	const add = root + "/migrations/app/20261223T1742_add_slug/"
	const init = root + "/migrations/app/20261223T1742_init/"
	const later = root + "/migrations/app/20261223T1743_another/"
	const creation = `{"createdAt":"2026-12-23T17:42:38.607Z"}`
	for _, sample := range []struct{ name, metadata, first string }{
		{"sibling metadata", creation, init},
		{"missing metadata", "", add},
		{"invalid metadata", "invalid", add},
		{"equal timestamps", `{"createdAt":"2026-12-23T17:42:42.524Z"}`, add},
	} {
		t.Run(sample.name, func(t *testing.T) {
			files := map[string]string{
				init + "ops.json": "[]", add + "ops.json": "[]", later + "ops.json": "[]",
				add + "migration.json":   `{"createdAt":"2026-12-23T17:42:42.524Z"}`,
				later + "migration.json": creation,
			}
			if sample.metadata != "" {
				files[init+"migration.json"] = sample.metadata
			}
			fs := vfstest.FromMap(files, false)
			discovery, err := Discover(fs, root, "")
			if err != nil {
				t.Fatal(err)
			}
			loaded, _, err := LoadMigrations(fs, discovery.Files, root, nil)
			if err != nil || len(loaded) != 3 || loaded[0].Path != sample.first+"ops.json" || loaded[2].Path != later+"ops.json" {
				t.Fatalf("unexpected plan order: %v, err %v", loaded, err)
			}
		})
	}
}
