package ormprisma

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestSchemaDiscoveryNamesWhatItCouldNotRead(t *testing.T) {
	disk := vfstest.FromMap(map[string]string{
		"/repo/.git/HEAD":            "",
		"/repo/package.json":         "{}",
		"/repo/prisma/schema.prisma": "model User {}",
		"/repo/closed/a.ts":          "",
	}, true)
	for _, refused := range []struct{ path, code string }{
		{"/repo/prisma/schema.prisma", "EPERM"},
		{"/repo/closed", "EACCES"},
	} {
		program := &rule.Program{Scan: &rule.Scan{CurrentDirectory: "/repo"}}
		program.FS = testprogram.UnreadableFS{FS: disk, Program: program, Paths: []string{refused.path}}

		// Rules pass the inventory, as prismaFileSystem hands it out.
		schemaDelegates(programOwnerInventory(program, "/repo"), "/repo")

		want := []string{"Note: could not read " + filepath.FromSlash(refused.path) + " (" + refused.code +
			"); its Prisma schema models were skipped."}
		if notes := program.TakeNotes(); !slices.Equal(notes, want) {
			t.Errorf("notes %q, want %q", notes, want)
		}
	}
}
