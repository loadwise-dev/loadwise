package engine

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestUnresolvedPrisma8Imports(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/@prisma/orm-postgres/runtime.d.ts": "export default function postgres(): unknown;",
		"imports.ts": `import postgres from "@prisma/orm-postgres/runtime";
import { sqlite } from "@prisma/orm-sqlite";
import mysql from "@prisma/orm-mysql/runtime";
import mariadb from "@prisma/orm-mariadb/runtime";
import "@prisma/orm-sqlite/runtime";
import "@prisma/orm-postgres-extra";
import "@prisma/client";`,
		"other.ts": `import postgres from "@prisma/orm-postgres";`,
	})
	for file, want := range map[string][]string{
		"imports.ts": {"@prisma/orm-sqlite", "@prisma/orm-mysql", "@prisma/orm-mariadb", "@prisma/client"},
		"other.ts":   {"@prisma/orm-postgres"},
	} {
		if got := unresolvedPackagesOf(project.Engine, project.File(t, file)); !slices.Equal(got, want) {
			t.Errorf("%s unresolved packages = %v, want %v", file, got, want)
		}
	}
}
