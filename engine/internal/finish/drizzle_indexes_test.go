package finish

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestDrizzleGeneratorInParentPackage(t *testing.T) {
	const root = "/app/packages/db"
	const script = `{"scripts":{"db":"drizzle-kit generate && node scripts/cleanup.js"}}`
	const config = `export default {dialect:"postgresql",schema:"./packages/db/src",out:"./packages/db/migrations"} satisfies Config;`
	for _, example := range []struct {
		name, command, config string
		want                  bool
	}{
		{"static project config", script, config, true},
		{"conflicting package config", script, config, false},
		{"another package command", script, config, false},
		{"nested repo", script, config, false},
		{"other schema", script, strings.Replace(config, "packages/db/src", "packages/other/src", 1), false},
		{"other output", script, strings.Replace(config, "packages/db/migrations", "other/migrations", 1), false},
		{"another generator", strings.Replace(script, "node scripts/cleanup.js", "drizzle-kit generate --config=other.ts", 1), config, false},
		{"shell override", strings.Replace(script, "generate &&", "generate --config=other.ts &&", 1), config, false},
		{"dynamic config", script, strings.Replace(config, "\"./packages/db/src\"", "process.env.SCHEMA", 1), false},
	} {
		files := map[string]string{"/app/package.json": example.command, "/app/drizzle.config.ts": example.config, root + "/package.json": "{}", root + "/src/accounts.ts": ""}
		switch example.name {
		case "conflicting package config":
			files[root+"/drizzle.local.config.ts"] = config
		case "another package command":
			files[root+"/package.json"] = script
		case "nested repo":
			files[root+"/.git"] = ""
		}
		env := &Env{Cwd: "/app", Path: nodepath.Posix, FS: vfstest.FromMap(files, true)}
		generator := env.drizzleGenerator(root)
		if got := generator.dialect == "postgres" && generator.out == root+"/migrations" && generator.includes(root+"/src/accounts.ts"); got != example.want {
			t.Errorf("%s: got %#v", example.name, generator)
		}
	}
}

func TestJournaledDrizzleIndexNeedsVisibleSource(t *testing.T) {
	const manifest = `{"scripts":{"generate":"drizzle-kit generate"}}`
	const config = `export default { schema: './schema.ts', out: './migrations', dialect: 'sqlite' }`
	for _, example := range []struct {
		name, schema, signature, reason string
		all, hidden                     bool
	}{
		{"both declarations", "schema.ts", "pair", "", false, true},
		{"all findings", "schema.ts", "pair", "", true, true},
		{"other package", "other/schema.ts", "pair", "", false, false},
		{"changed schema", "schema.ts", "stale", "", false, false},
		{"unreported source", "schema.ts", "pair", "reviewed", false, false},
		{"changed only", "schema.ts", "pair", "", false, false},
		{"active baseline", "schema.ts", "pair", "", false, false},
		{"another output", "schema.ts", "pair", "", false, false},
		{"multiple configs", "schema.ts", "pair", "", false, false},
		{"another schema", "unused.ts", "pair", "", false, false},
		{"multiple migrations", "schema.ts", "pair", "", false, false},
		{"filtered generator", "schema.ts", "pair", "", false, false},
		{"local defineConfig", "schema.ts", "pair", "", false, false},
		{"explicit generator", "schema.ts", "pair", "", false, true},
	} {
		files := map[string]string{
			"/project/package.json": manifest, "/project/other/package.json": "{}",
			"/project/drizzle.config.ts": config,
			"/project/schema.ts":         "",
		}
		run := SourceRun{IncludeContextual: &example.all}
		switch example.name {
		case "active baseline":
			run.Baseline = func(*jsv.Object, []*jsv.Object) BaselineResult { return BaselineResult{} }
		case "changed only":
			run.ChangedLines = true
		case "multiple configs":
			files["/project/drizzle.other.config.ts"] = config
		case "another output":
			files["/project/drizzle.config.ts"] = strings.Replace(config, "migrations", "other", 1)
		case "filtered generator":
			files["/project/drizzle.config.ts"] = strings.Replace(config, "{", "{tablesFilter:['other'],", 1)
		case "local defineConfig":
			files["/project/drizzle.config.ts"] = "const defineConfig = (config) => ({...config, schema: './other.ts'}); export default defineConfig(" + strings.TrimPrefix(config, "export default ") + ")"
		case "explicit generator":
			files["/project/package.json"] = `{"scripts":{"generate":"bunx drizzle-kit generate --dialect sqlite --schema ./schema.ts --out ./migrations"}}`
			files["/project/drizzle.config.ts"] = strings.Replace(config, "migrations", "other", 1)
		}
		env := &Env{Cwd: "/project", Path: nodepath.Posix, FS: vfstest.FromMap(files, true)}
		source := jsv.NewObject()
		source.Set("ruleId", "index-redundant-prefix")
		source.Set("file", example.schema)
		source.Set("line", float64(19))
		source.Set("contextualReason", example.reason)
		source.SetSymbol("drizzleIndexSource", []any{"sqlite " + example.signature})
		migration := jsv.NewObject()
		migration.Set("ruleId", "index-redundant-prefix")
		migration.Set("file", "migrations/0001_accounts.sql")
		migration.SetSymbol("drizzleIndexMigration", "sqlite pair")
		report := jsv.NewObject()
		SetFindings(report, []*jsv.Object{source, migration})
		if example.name == "multiple migrations" {
			SetFindings(report, []*jsv.Object{source, migration, migration})
		}
		rows := env.SelectSourceFindings(report, SkippedRules{}, run.selectOptions())
		reason := migration.Str("contextualReason")
		if (reason != "") != example.hidden || (example.hidden && !strings.Contains(reason, "schema.ts:19")) {
			t.Errorf("%s: unexpected reason %q", example.name, reason)
		}
		if example.hidden && len(rows) != 1 && !example.all || example.all && len(rows) != 2 {
			t.Errorf("%s: got %d rows", example.name, len(rows))
		}
	}
}
