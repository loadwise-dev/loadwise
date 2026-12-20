package perfanalysis

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestUnpreparedReferencesNoteUsesScanDirectory(t *testing.T) {
	const directory = "/work"
	references := []string{"app/.nuxt/tsconfig.json", "/work/shared/.nuxt/tsconfig.json"}
	got := UnpreparedReferencesNote(directory, "./app/tsconfig.json", references, true)
	want := "Note: " + filepath.FromSlash("/work/app/tsconfig.json") +
		" references configs that are not generated yet (.nuxt/tsconfig.json, ../shared/.nuxt/tsconfig.json); checked the sources in " +
		filepath.FromSlash("/work/app") + " with default settings."
	if !strings.HasPrefix(got, want) {
		t.Errorf("note = %q, want prefix %q", got, want)
	}
}

func TestPackageNameOf(t *testing.T) {
	cases := map[string]string{
		"pg":                  "pg",
		"pg/lib/client":       "pg",
		"@prisma/client":      "@prisma/client",
		"@prisma/client/edge": "@prisma/client",
		"@scope":              "@scope/undefined",
	}
	for specifier, want := range cases {
		if got := system.PackageNameOf(specifier); got != want {
			t.Errorf("system.PackageNameOf(%q) = %q, want %q", specifier, got, want)
		}
	}
}

func TestDirname(t *testing.T) {
	cases := map[string]string{
		"/a/b":   "/a",
		"/a":     "/",
		"/":      "/",
		"C:/a":   "C:/",
		"C:/":    "C:/",
		"C:/a/b": "C:/a",
	}
	for target, want := range cases {
		if got := dirname(target); got != want {
			t.Errorf("dirname(%q) = %q, want %q", target, got, want)
		}
	}
}

func TestIsTypeormModule(t *testing.T) {
	cases := map[string]bool{
		"typeorm":           true,
		"@n8n/typeorm":      true,
		"@/typeorm":         false,
		"@nestjs/typeorm":   true, // excluded by familyModule, not by the pattern
		"typeorm/x":         false,
		"@a/b/typeorm":      false,
		"mongoose":          false,
		"@scope/typeorm-ex": false,
	}
	for module, want := range cases {
		if got := isTypeormModule(module); got != want {
			t.Errorf("isTypeormModule(%q) = %v, want %v", module, got, want)
		}
	}
}

func TestManifestDependencyNamesKeepsFileOrder(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/p/package.json": "\uFEFF{\"name\":\"x\",\"devDependencies\":{\"zod\":\"1\",\"a\":\"1\"},\"dependencies\":{\"pg\":\"1\",\"@prisma/client\":\"2\"},\"peerDependencies\":[1,[2]],\"scripts\":{\"dependencies\":1}}",
		"/q/package.json": "[1]",
		"/r/package.json": "{broken",
		"/s/package.json": "{\"dependencies\":{\"b\":1,\"2\":1,\"1\":1,\"01\":1},\"devDependencies\":\"ab\"}",
	}, true)
	// Object.keys of the peerDependencies array lists its indices.
	want := []string{"pg", "@prisma/client", "zod", "a", "0", "1"}
	if got := manifestDependencyNames(fileSystem, "/p/package.json"); !reflect.DeepEqual(got, want) {
		t.Errorf("manifestDependencyNames = %v, want %v", got, want)
	}
	if got := manifestDependencyNames(fileSystem, "/q/package.json"); len(got) != 0 {
		t.Errorf("array manifest names = %v, want none", got)
	}
	if got := manifestDependencyNames(fileSystem, "/r/package.json"); len(got) != 0 {
		t.Errorf("broken manifest names = %v, want none", got)
	}
	// Integer-like keys come first in ascending order, a string value lists its character indices.
	if got, want := manifestDependencyNames(fileSystem, "/s/package.json"), []string{"1", "2", "b", "01", "0", "1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("integer key order = %v, want %v", got, want)
	}
	if got := manifestDependencyNames(fileSystem, "/missing/package.json"); len(got) != 0 {
		t.Errorf("missing manifest names = %v, want none", got)
	}
}

func TestMissingPackageNoteText(t *testing.T) {
	cases := map[string]string{
		"@prisma/client":  "Note: @prisma/client is imported but not installed or its client is not generated; its checks run with reduced precision from schema.prisma model names until `npm install` and `prisma generate`.",
		"mysql2":          "Note: mysql2 is imported but not installed; its type-based checks need `npm install` and were skipped; source checks still run where supported.",
		"typeorm":         "Note: typeorm is imported but not installed; its checks run with reduced precision from declarations until `npm install`.",
		"pg":              "Note: pg is imported but not installed; its checks run with reduced precision from client construction in the source until `npm install`.",
		"mongoose":        "Note: mongoose is imported but not installed; its checks run with reduced precision from model definitions in the source until `npm install`.",
		"@mikro-orm/core": "Note: @mikro-orm/core is imported but not installed; its checks need `npm install` and were skipped.",
	}
	for packageName, want := range cases {
		if got := formatMissingPackagesNote(packageName); got != want {
			t.Errorf("formatMissingPackagesNote(%q) =\n%q\nwant\n%q", packageName, got, want)
		}
	}
	want := "Note: knex is a dependency but not installed; its checks run with reduced precision from client construction in the source until `npm install`."
	if got := formatUninstalledDependencyNote("knex"); got != want {
		t.Errorf("formatUninstalledDependencyNote = %q, want %q", got, want)
	}
}

func TestOptionsWithFallbackJsx(t *testing.T) {
	options := &core.CompilerOptions{}
	if got := OptionsWithFallbackJsx([]string{"a.ts"}, options, true); got != options {
		t.Errorf("no JSX root should keep the options")
	}
	if got := OptionsWithFallbackJsx([]string{"a.TSX"}, options, false); got != options {
		t.Errorf("an inherited base should keep the options")
	}
	got := OptionsWithFallbackJsx([]string{"a.ts", "b.TSX"}, options, true)
	if got == options || got.Jsx != core.JsxEmitPreserve {
		t.Errorf("missing base with a JSX root should copy the options with jsx preserve, got %+v", got.Jsx)
	}
	if options.Jsx != core.JsxEmitNone {
		t.Errorf("the original options must stay unchanged")
	}
}

func TestAnalyzesSchemaTooling(t *testing.T) {
	if !AnalyzesSchemaTooling(nil) {
		t.Errorf("undefined analyzers analyze schema tooling")
	}
	if AnalyzesSchemaTooling([]string{}) {
		t.Errorf("an empty analyzer list does not")
	}
	if !AnalyzesSchemaTooling([]string{"security", "performance"}) || AnalyzesSchemaTooling([]string{"security"}) {
		t.Errorf("only the performance pillar analyzes schema tooling")
	}
}

func TestSchemaToolingTrackerPlan(t *testing.T) {
	untracked := SchemaToolingTracker(false, func(file string) string { return file })
	if plan := untracked.Plan(false); plan != (SchemaToolingPlan{}) {
		t.Errorf("an untracked tracker plans nothing, got %+v", plan)
	}
	tracker := SchemaToolingTracker(true, func(file string) string { return file })
	if plan := tracker.Plan(true); plan.RecordsFiles || plan.Enables {
		t.Errorf("references before any enabled program record nothing, got %+v", plan)
	}
	if plan := tracker.Plan(false); !plan.RecordsFiles || !plan.Enables {
		t.Errorf("a program without references records and enables, got %+v", plan)
	}
	if plan := tracker.Plan(true); !plan.RecordsFiles || plan.Enables {
		t.Errorf("references after an enabled program still record, got %+v", plan)
	}
}

func TestSchemaToolingTrackerAddUsesSumsCounts(t *testing.T) {
	tracker := SchemaToolingTracker(true, func(file string) string { return file })
	tracker.AddUses([]ProgramFileUses{{File: "a", Names: []NameCount{{"x", 1}, {"y", 2}}}})
	tracker.AddUses([]ProgramFileUses{{File: "a", Names: []NameCount{{"x", 3}}}})
	counts, _ := tracker.programsForFile.Get("a")
	if x, _ := counts.Get("x"); x != 4 {
		t.Errorf("x = %d, want 4", x)
	}
	if got := counts.Keys(); !reflect.DeepEqual(got, []string{"x", "y"}) {
		t.Errorf("name order = %v", got)
	}
}

func TestEmailProgramRoutesGoUndefinedOnConflict(t *testing.T) {
	set := EmailPrograms()
	first, second := "/a", "/b"
	set.AddRoutes([]EmailRouteUse{{File: "/x.tsx", Route: &first}, {File: "/y.tsx", Route: &first}})
	set.AddRoutes([]EmailRouteUse{{File: "/x.tsx", Route: &first}, {File: "/y.tsx", Route: &second}})
	if route, _ := set.routes.Get(system.FileKey("/x.tsx")); route == nil || *route != "/a" {
		t.Errorf("a repeated route stays, got %v", route)
	}
	if route, _ := set.routes.Get(system.FileKey("/y.tsx")); route != nil {
		t.Errorf("a conflicting route becomes undefined, got %v", *route)
	}
}

func TestUnpreparedFolderAndJsBoundary(t *testing.T) {
	scopes := newLeftOutScopes()
	scope := "/app"
	folder := ConfigFolder{Config: "/app/tsconfig.json", Scope: &scope}
	RecordJavaScriptBoundary(scopes, folder, JavaScriptBoundary{})
	RecordJavaScriptBoundary(scopes, ConfigFolder{Config: "/app/tsconfig.build.json", Scope: &scope, Explicit: true}, JavaScriptBoundary{})
	leftOut, _ := scopes.Get("/app")
	if !leftOut.ChecksLeftOut || !reflect.DeepEqual(leftOut.Configs, []string{"/app/tsconfig.json", "/app/tsconfig.build.json"}) {
		t.Errorf("left out scope = %+v", leftOut)
	}
	RecordJavaScriptBoundary(scopes, folder, JavaScriptBoundary{AllowsJs: true})
	if scopes.Len() != 1 {
		t.Errorf("allowJs must not change the scopes")
	}
	RecordJavaScriptBoundary(scopes, folder, JavaScriptBoundary{Companion: true})
	if scopes.Len() != 0 {
		t.Errorf("a companion jsconfig removes the scope")
	}
}

func newLeftOutScopes() *jskit.Map[string, *LeftOutScope] {
	return jskit.NewMap[string, *LeftOutScope]()
}
