package typeorm

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

// node_modules is ignored by git, so these projects are written here instead of testdata.
func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()
	folder := t.TempDir()
	for name, text := range files {
		path := filepath.Join(folder, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return folder
}

func TestPackageBaseClassIsUnknown(t *testing.T) {
	folder := writeProject(t, map[string]string{
		"a.ts":                                   "import { Base } from 'some-package';\nimport { Local } from './local';\nclass User extends Base {}\nclass Team extends Local {}\n",
		"local.ts":                               "export class Local {\n  @DeleteDateColumn() removedAt!: Date;\n}\n",
		"node_modules/some-package/package.json": `{ "name": "some-package", "types": "index.ts" }`,
		"node_modules/some-package/index.ts":     "export class Base {}\n",
	})
	loader := sourcetest.NewDiskLoader(folder)
	classes := newEntityClasses(loader)
	if column, known := classes.softDeleteColumn(loader.Load("a.ts"), "User"); known {
		t.Errorf("a package's class must stay unknown, got %q", column)
	}
	if column, known := classes.softDeleteColumn(loader.Load("a.ts"), "Team"); !known || column != "removedAt" {
		t.Errorf("local base class: got %q, %v", column, known)
	}
}

func TestPrismaClientVersionOfNearestPackage(t *testing.T) {
	folder := writeProject(t, map[string]string{
		"src/deep/a.ts": "",
		"node_modules/@prisma/client/package.json": `{ "version": "6.2.1" }`,
	})
	version := prismaClientVersion(filepath.Join(folder, "src", "deep", "a.ts"), sourcetest.NewDiskLoader(folder))
	if !versionAtLeast(version, 6, 2) || versionAtLeast(version, 6, 3) {
		t.Errorf("version %q", version)
	}
}
