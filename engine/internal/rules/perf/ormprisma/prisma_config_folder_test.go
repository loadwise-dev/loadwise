package ormprisma

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// prisma.config is read as text, so a config that throws still names the schema folder.
func TestPrismaConfigNamesASchemaFolderWithoutRunning(t *testing.T) {
	files := vfstest.FromMap(map[string]string{
		"/repo/prisma.config.ts":   "throw new Error('must not run');\nexport default defineConfig({ schema: 'db/schema' });",
		"/repo/db/schema/a.prisma": "model A { id Int @id }",
		"/repo/db/schema/b.prisma": "model B { id Int @id }",
	}, true)
	want := []string{"/repo/db/schema/a.prisma", "/repo/db/schema/b.prisma"}
	if got := findPrismaSchemaFiles(files, "/repo"); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
