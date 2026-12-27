package finish

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestInlineConstraintNeedsProofFromMigrationHistory(t *testing.T) {
	const manifest = `{"scripts":{"generate":"drizzle-kit generate"}}`
	const config = `export default { schema: './schema.ts', out: './migrations', dialect: 'postgresql' }`
	const column = `CREATE TABLE IF NOT EXISTS "Talk" ("id" text PRIMARY KEY NOT NULL, "slug" text, CONSTRAINT "Talk_id_unique" UNIQUE("id"));`
	const reference = `ALTER TABLE "vote" ADD CONSTRAINT "vote_fk" FOREIGN KEY ("id") REFERENCES "public"."Talk"("id");`
	for _, example := range []struct {
		name, first, second string
		hidden              bool
	}{
		{"one statement", column, "", true},
		{"other changes", column, reference + `--> statement-breakpoint
ALTER TABLE "Talk" ADD CONSTRAINT "Talk_slug_unique" UNIQUE("slug");--> statement-breakpoint
ALTER TABLE "Talk" DROP CONSTRAINT "Talk_user_fk";`, true},
		{"added later", `CREATE TABLE "Talk" ("id" text PRIMARY KEY NOT NULL);`, `ALTER TABLE "Talk" ADD CONSTRAINT "Talk_id_unique" UNIQUE("id");`, false},
		{"added again", column, `ALTER TABLE "Talk" ADD CONSTRAINT "again" UNIQUE("id");`, false},
		{"unique index", column, `CREATE UNIQUE INDEX "again" ON "Talk" ("id");`, false},
		{"renamed table", column, `ALTER TABLE "Talk" RENAME TO "Old";`, false},
		{"dropped constraint", column, `ALTER TABLE "Talk" DROP CONSTRAINT "Talk_id_unique";`, false},
		{"created twice", column, column, false},
		{"deferrable", `CREATE TABLE "Talk" ("id" text PRIMARY KEY, CONSTRAINT "u" UNIQUE("id") DEFERRABLE);`, "", false},
		{"missing migration", "", "", false},
		{"hand-run script", column, "", false},
	} {
		files := map[string]string{
			"/project/package.json": manifest, "/project/drizzle.config.ts": config, "/project/schema.ts": "",
			"/project/migrations/meta/_journal.json": `{"entries":[{"tag":"0000_a"},{"tag":"0001_b"}]}`,
			"/project/migrations/0000_a.sql":         example.first,
			"/project/migrations/0001_b.sql":         example.second,
		}
		if example.name == "missing migration" {
			delete(files, "/project/migrations/0001_b.sql")
			files["/project/migrations/0000_a.sql"] = column
		}
		if example.name == "hand-run script" {
			files["/project/migrations/fix.sql"] = `ALTER TABLE "Talk" ADD CONSTRAINT "again" UNIQUE("id");`
		}
		env := &Env{Cwd: "/project", Path: nodepath.Posix, FS: vfstest.FromMap(files, true)}
		finding := jsv.NewObject()
		finding.Set("file", "schema.ts")
		finding.SetSymbol("drizzleInlineConstraint", []any{"Talk", "id"})
		env.explainInlineConstraints([]*jsv.Object{finding})
		if got := finding.Str("contextualReason") != ""; got != example.hidden {
			t.Errorf("%s: hidden %v", example.name, got)
		}
	}
}

func TestInlineConstraintHistoryThatProvesNothing(t *testing.T) {
	const table = `CREATE TABLE "Talk" ("id" text PRIMARY KEY NOT NULL, "slug" text, CONSTRAINT "Talk_id_unique" UNIQUE("id"));`
	const introspected = "-- Current sql file was generated after introspecting the database\n"
	for _, example := range []struct {
		name, journaled, script string
		hidden                  bool
	}{
		{"trigger", table + `--> statement-breakpoint
CREATE TRIGGER "touch" BEFORE UPDATE ON "Talk" FOR EACH ROW EXECUTE FUNCTION touch();`, "", true},
		{"commented change", table + `--> statement-breakpoint
/* ALTER TABLE "Talk" ADD CONSTRAINT "again" UNIQUE("id"); */`, "", true},
		{"written from a live database", introspected + table, "", false},
		{"other table written from a live database", table, introspected + `CREATE TABLE "Vote" ("id" text PRIMARY KEY);`, true},
		{"commented table", "/*\n" + table + "\n*/", "", false},
		{"table outside the journal", "SELECT 1;", table, false},
		{"second dropped constraint", table + `ALTER TABLE "Talk" DROP CONSTRAINT "Talk_user_fk", DROP CONSTRAINT "Talk_pkey";`, "", false},
		{"change after a quoted comment mark", table + `ALTER TABLE "Talk" ALTER "slug" SET DEFAULT '--'; ALTER TABLE "Talk" ADD UNIQUE("id");`, "", false},
		{"built statement", table + `DO $$ BEGIN EXECUTE change; END $$;`, "", false},
		{"column renamed without its keyword", table + `ALTER TABLE "Talk" RENAME "id" TO "old";`, "", false},
	} {
		env := &Env{Cwd: "/project", Path: nodepath.Posix, FS: vfstest.FromMap(map[string]string{
			"/project/migrations/meta/_journal.json": `{"entries":[{"tag":"0000_a"}]}`,
			"/project/migrations/0000_a.sql":         example.journaled,
			"/project/migrations/script.sql":         example.script,
		}, true)}
		if got := onlyInlineConstraint(env.drizzleHistory("/project/migrations"), "Talk", []string{"id"}); got != example.hidden {
			t.Errorf("%s: hidden %v", example.name, got)
		}
	}
}
