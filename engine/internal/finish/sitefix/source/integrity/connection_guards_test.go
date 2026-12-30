package integrity

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestCheckoutPreservesCommentsAndCallsWithArguments(t *testing.T) {
	const rule = "pg-unreleased-checkout"
	for _, checkout := range []string{
		"(await pool.connect(done))",
		"(await /* keep */ pool.connect())",
		"(await pool.connect(/* keep */))",
	} {
		text := checkout + ".query('SELECT 1');"
		project := sourcetest.NewProject(t, Builders(), map[string]string{"db.ts": text})
		if project.Build(t, rule, "db.ts", "pool.connect") != nil {
			t.Errorf("unexpected removal of %s", checkout)
		}
	}
	const original = "(await pool.connect()).query('SELECT 1'); // keep"
	project := sourcetest.NewProject(t, Builders(), map[string]string{"db.ts": original})
	fix := project.Build(t, rule, "db.ts", "pool.connect")
	wantText(t, original, fix, "pool.query('SELECT 1'); // keep")
}

func TestHoistingOnlyRemovesPlainCloseCalls(t *testing.T) {
	const rule = "pool-created-per-request-or-item"
	const start = "import { Pool } from 'pg';\nasync function run() {\n  const pool = new Pool();\n  "
	for _, closeCall := range []string{
		"pool.end(() => audit());",
		"pool.end(/* keep */);",
		"await /* keep */ pool.end();",
	} {
		text := start + closeCall + "\n}\n"
		project := sourcetest.NewProject(t, Builders(), map[string]string{"db.ts": text})
		if project.Build(t, rule, "db.ts", "new Pool") != nil {
			t.Errorf("unexpected removal of %s", closeCall)
		}
	}
	const original = start + "await pool.end();\n}\n"
	project := sourcetest.NewProject(t, Builders(), map[string]string{"db.ts": original})
	fix := project.Build(t, rule, "db.ts", "new Pool")
	if fix == nil || strings.Contains(applied(original, fix.Edits), "pool.end()") {
		t.Fatal("a plain close should be removed when hoisting the pool")
	}
}
