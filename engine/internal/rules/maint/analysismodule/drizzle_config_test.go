package analysismodule

import "testing"

func TestDrizzleConfigSchemasAreEntryPoints(t *testing.T) {
	contents := map[string]string{
		"package.json": `{"name":"app","private":true}`,
		"drizzle.postgres.config.ts": `import { defineConfig } from "drizzle-kit"
export default defineConfig({ schema: "./db/schema/postgres.ts", out: "./drizzle/postgres", dialect: "postgresql" })`,
		"drizzle.config.mysql.ts": `export default { schema: ["./db/schema/mysql.ts", "./db/shared/auth.ts"], dialect: "mysql" }`,
		"packages/store/drizzle.config.ts": `import { defineConfig } from "drizzle-kit"
export default defineConfig({ schema: "./src/tables/*.table.ts", dialect: "sqlite" })`,
		"packages/legacy/drizzle.config.json": `{"schema": "./schema.ts", "out": "./migrations"}`,
	}
	named := []string{"db/schema/postgres.ts", "db/schema/mysql.ts", "db/shared/auth.ts",
		"packages/store/src/tables/user.table.ts", "packages/legacy/schema.ts"}
	unnamed := []string{"db/schema/sqlite.ts", "db/shared/helpers.ts", "packages/store/src/tables/index.ts",
		"packages/store/src/user.table.ts"}
	sourceFiles := append(append([]string{}, named...), unnamed...)
	inventory := append([]string{"package.json", "drizzle.postgres.config.ts", "drizzle.config.mysql.ts",
		"packages/store/drizzle.config.ts", "packages/legacy/drizzle.config.json"}, sourceFiles...)
	assertEntryPoints(t, "/project", contents, inventory, sourceFiles, named, unnamed)
}

// A config at the package root still names files of a scanned subfolder.
func TestDrizzleConfigAboveScannedFolder(t *testing.T) {
	contents := map[string]string{
		"package.json":      `{"name":"app","private":true}`,
		"drizzle.config.ts": `export default { schema: "./server/db/schema.ts", dialect: "sqlite" }`,
	}
	sourceFiles := []string{"db/schema.ts", "db/queries.ts"}
	assertEntryPoints(t, "/project/server", contents, sourceFiles, sourceFiles, sourceFiles[:1], sourceFiles[1:])
}

// A scan that excludes config files still reads the default config at its root.
func TestExcludedDrizzleConfigStillNamesSchema(t *testing.T) {
	contents := map[string]string{
		"package.json":      `{"name":"app","private":true}`,
		"drizzle.config.ts": `export default { schema: "./db/schema.ts", dialect: "sqlite" }`,
	}
	sourceFiles := []string{"db/schema.ts", "db/queries.ts"}
	inventory := append([]string{"package.json"}, sourceFiles...)
	assertEntryPoints(t, "/project", contents, inventory, sourceFiles, sourceFiles[:1], sourceFiles[1:])
}

func TestDrizzleConfigName(t *testing.T) {
	for _, name := range []string{"drizzle.config.ts", "drizzle.postgres.config.ts", "drizzle.config.pg.ts",
		"drizzle-dev.config.mjs", "drizzle.config.json"} {
		if !isDrizzleConfig(name) {
			t.Errorf("%s is not read as a drizzle config", name)
		}
	}
	for _, name := range []string{"drizzle.ts", "my-drizzle.config.ts", "drizzle.config.yaml", "drizzle.schema.ts"} {
		if isDrizzleConfig(name) {
			t.Errorf("%s is read as a drizzle config", name)
		}
	}
}
