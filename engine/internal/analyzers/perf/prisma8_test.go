package perf

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestPrisma8Coverage(t *testing.T) {
	original := analyzers.IsTestSourceIn
	analyzers.IsTestSourceIn = func(*rule.Context, string) bool { return false }
	t.Cleanup(func() { analyzers.IsTestSourceIn = original })
	project := testprogram.New(t, map[string]string{
		"app.ts":   "import { db } from '@prisma/orm-mongo/runtime'; import '@prisma/orm-mongo';",
		"other.ts": "import '@prisma/orm-mongo-client'; import '@prisma/orm-postgres'; import '@prisma/orm-sqlite';",
	})
	scan := project.Engine.Scan
	scan.Policy = &rule.Policy{}
	analyzeFile(rule.NewContext(scan, project.Engine, project.File(t, "other.ts"), "performance"))
	if notes := project.Engine.TakeNotes(); len(notes) != 0 {
		t.Fatalf("unexpected note %v", notes)
	}
	// A shard can take the program's notes before the next file is analysed.
	for range 2 {
		analyzeFile(rule.NewContext(scan, project.Engine, project.File(t, "app.ts"), "performance"))
		if notes := project.Engine.TakeNotes(); len(notes) != 1 || !strings.Contains(notes[0], "@prisma/orm-mongo") {
			t.Fatalf("missing Prisma 8 coverage note %v", notes)
		}
	}
}
