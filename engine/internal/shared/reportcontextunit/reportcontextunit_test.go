package reportcontextunit

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func identity(file string) string { return file }

func TestRootOwnersGivesSharedRootToItsOwner(t *testing.T) {
	entries := []OwnedEntry{
		{Config: "/repo/a/tsconfig.json", FileNames: []string{"/repo/a/src/x.ts", "/repo/core/src/y.ts"}},
		{Config: "/repo/core/tsconfig.json", FileNames: []string{"/repo/core/src/y.ts"}},
	}
	analyzes := RootOwners(nil, "/repo", entries, identity, nil, nil)
	if analyzes("/repo/a/tsconfig.json", "/repo/core/src/y.ts") {
		t.Fatal("a shared root must be analyzed by its owner only")
	}
	if !analyzes("/repo/core/tsconfig.json", "/repo/core/src/y.ts") {
		t.Fatal("the owner analyzes its root")
	}
	if !analyzes("/repo/a/tsconfig.json", "/repo/a/src/x.ts") {
		t.Fatal("a config analyzes its own root")
	}
	if !analyzes("/repo/a/tsconfig.json", "/elsewhere/z.ts") {
		t.Fatal("a root nobody owns is analyzed by every config that lists it")
	}
}

func TestRootOwnersWithoutOwnersAnalyzesEveryRoot(t *testing.T) {
	entries := []OwnedEntry{{Config: "/repo/a/tsconfig.json", FileNames: []string{"/outside/x.ts"}}}
	if !RootOwners(nil, "/repo", entries, identity, nil, nil)("/repo/a/tsconfig.json", "/outside/x.ts") {
		t.Fatal("expected every root to be analyzed")
	}
}

func TestEntryRootOwnersKeepsEveryRootForProjectReferencesAndParseFailures(t *testing.T) {
	entries := []model.ScanEntry{{Config: "/a/tsconfig.json"}, {Config: "/b/tsconfig.json"}}
	references := func(config string) (*ParsedCommandLine, error) {
		return &ParsedCommandLine{ProjectReferences: []string{"../c"}}, nil
	}
	if !EntryRootOwners(nil, "/", entries, references, identity, nil)("/a/tsconfig.json", "/b/x.ts") {
		t.Fatal("project references keep every root")
	}
	if !EntryRootOwners(nil, "/", entries[:1], references, identity, nil)("/a/tsconfig.json", "/b/x.ts") {
		t.Fatal("a single entry keeps every root")
	}
}

func TestGlobalsReader(t *testing.T) {
	files := map[string]string{
		"/m.ts":     "import a from 'a';\nexport const x = 1;",
		"/s.ts":     "const x = 1;",
		"/g.ts":     "export {};\ndeclare global { interface Window {} }",
		"/css.ts":   "import './styles.css';\nexport {};",
		"/setup.ts": "import 'jest-extended';",
		"/c.js":     "module.exports = {};",
		"/ref.ts":   "/// <reference types=\"node\" />\nexport {};",
		"/m.mts":    "const x = 1;",
	}
	read := func(file string) (string, bool) { text, ok := files[file]; return text, ok }
	changes := globalsReader(read)
	expected := map[string]bool{"/m.ts": false, "/s.ts": true, "/g.ts": true, "/css.ts": false, "/setup.ts": true, "/c.js": false, "/ref.ts": true, "/m.mts": false, "/missing.ts": true}
	for file, want := range expected {
		if got := changes(file); got != want {
			t.Errorf("%s: got %v, want %v", file, got, want)
		}
	}
}

func TestBareImportsReader(t *testing.T) {
	text := "import a from 'react';\nimport b from './local';\nconst c = require(\"lodash\");\nexport * from '/abs';\nawait import('zod')"
	read := func(file string) (string, bool) { return text, true }
	got := bareImportsReader(read)("/x.ts")
	want := []string{"react", "lodash", "zod"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestMapsSpecifier(t *testing.T) {
	options := &core.CompilerOptions{}
	if mapsSpecifier(options, "a") {
		t.Fatal("no paths maps nothing")
	}
}

func TestSyntaxKindSetAndMap(t *testing.T) {
	set := NewSyntaxKindSet(ast.KindCallExpression)
	if !set.Has(ast.KindCallExpression) || set.Has(ast.KindIdentifier) {
		t.Fatal("set membership")
	}
	table := NewSyntaxKindMap(KindEntry[string]{ast.KindCallExpression, "a"}, KindEntry[string]{ast.KindCallExpression, "b"})
	if value, ok := table.Get(ast.KindCallExpression); !ok || value != "b" {
		t.Fatal("a later entry wins")
	}
	if _, ok := table.Get(ast.KindIdentifier); ok {
		t.Fatal("missing kind")
	}
}

func TestOperationTablesKeepOrder(t *testing.T) {
	if got := ServiceLoopOperationsPackageOperations[0].Family; got != "typeorm" {
		t.Fatalf("first family %s", got)
	}
	if got := jskit.NewSet("a").Len(); got != 1 {
		t.Fatal("set")
	}
	if !PrismaOperations.Has("$executeRawUnsafe") || PrismaOperations.Len() != 21 {
		t.Fatalf("prisma operations: %d", PrismaOperations.Len())
	}
}

func TestEnvironmentSignatureIgnoresEmitAndLocationOptions(t *testing.T) {
	host := resolutionHost{fileSystem: vfstest.FromMap(map[string]string{"/repo/package.json": "{}"}, true), currentDirectory: "/repo"}
	base := func() *core.CompilerOptions {
		return &core.CompilerOptions{Types: []string{}, Strict: core.TSTrue}
	}
	withEmit := base()
	withEmit.OutDir = "/repo/a/dist"
	withEmit.ConfigFilePath = "/repo/a/tsconfig.json"
	withEmit.BaseUrl = "/repo/a"
	stricter := base()
	stricter.NoImplicitAny = core.TSTrue
	if environmentSignature(host, base()) != environmentSignature(host, withEmit) {
		t.Fatal("emit, config location and module mapping options must not change the signature")
	}
	if environmentSignature(host, base()) == environmentSignature(host, stricter) {
		t.Fatal("a type-relevant option must change the signature")
	}
}

func TestIsAbsolutePathIsNotAUrlOrBareDrive(t *testing.T) {
	for specifier, want := range map[string]bool{"/abs": true, "https://cdn/x": false, "react": false, "c:": false, "./x": false} {
		if got := isAbsolutePath(specifier); got != want {
			t.Fatalf("isAbsolutePath(%q) = %v, want %v", specifier, got, want)
		}
	}
}
