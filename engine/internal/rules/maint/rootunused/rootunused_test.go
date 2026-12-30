package rootunused

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func placementRules(pairs ...[2]any) []*model.PlacementRule {
	rules := []*model.PlacementRule{}
	for _, pair := range pairs {
		rules = append(rules, &model.PlacementRule{Suffix: pair[0], Under: pair[1]})
	}
	return rules
}

func TestCheckPlacementReportsFilesOutsideTheirFolder(t *testing.T) {
	rules := placementRules(
		[2]any{".service.ts", []any{"src/services"}},
		[2]any{".ts", []any{"src"}},
	)
	files := []string{"src/services/a.service.ts", "src/b.service.ts", "lib/c.ts", "src/d.ts", "README.md"}
	findings := CheckPlacement(files, rules)
	got := []string{}
	for _, finding := range findings {
		got = append(got, finding.File())
	}
	// The longest suffix wins, so b.service.ts is judged by .service.ts and c.ts by .ts.
	want := []string{"src/b.service.ts", "lib/c.ts"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
	wantMessage := "The project places files ending in .service.ts under src/services. Files outside that folder are harder to find and break the project layout. Move this file there and update imports that reference its old path."
	if findings[0].String("message") != wantMessage || findings[0].RuleID() != "file-placement" || findings[0].Line() != 1 {
		t.Fatalf("unexpected finding %v", findings[0])
	}
}

func TestCheckPlacementAcceptsProjectRootFolder(t *testing.T) {
	findings := CheckPlacement([]string{"a.test.ts"}, placementRules([2]any{".test.ts", []string{"."}}))
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %d", len(findings))
	}
}

func expectThrow(t *testing.T, message string, body func()) {
	t.Helper()
	defer func() {
		thrown, isThrown := recover().(*thrownError)
		if !isThrown || thrown.message != message {
			t.Fatalf("recovered %v, want %q", thrown, message)
		}
	}()
	body()
}

func TestCheckPlacementValidatesTheConfiguration(t *testing.T) {
	expectThrow(t, "placement[0].suffix must be a nonempty filename suffix.", func() {
		CheckPlacement(nil, placementRules([2]any{"a/b", []any{"src"}}))
	})
	expectThrow(t, "placement[1] duplicates placement suffix .ts.", func() {
		CheckPlacement(nil, placementRules([2]any{".ts", []any{"src"}}, [2]any{".ts", []any{"lib"}}))
	})
	expectThrow(t, "placement[0].under must list one or more project folders.", func() {
		CheckPlacement(nil, placementRules([2]any{".ts", []any{}}))
	})
	expectThrow(t, "placement[0].under must be a project-relative path.", func() {
		CheckPlacement(nil, placementRules([2]any{".ts", []any{"C:/src"}}))
	})
	expectThrow(t, "placement[0].under points outside the project.", func() {
		CheckPlacement(nil, placementRules([2]any{".ts", []any{"a/../.."}}))
	})
	expectThrow(t, "Placement source must be a project-relative path.", func() {
		CheckPlacement([]string{"/abs.ts"}, placementRules([2]any{".ts", []any{"src"}}))
	})
}

func TestWithoutListEntries(t *testing.T) {
	text := "export { a, b, c };"
	spans := [][2]int{{9, 10}, {12, 13}, {15, 16}}
	cases := []struct {
		removed []int
		want    string
	}{
		{[]int{1}, "export { a, c };"},
		{[]int{0}, "export { b, c };"},
		{[]int{2}, "export { a, b };"},
		{[]int{0, 1}, "export { c };"},
		{[]int{1, 2}, "export { a };"},
		{[]int{0, 1, 2}, "export {  };"},
	}
	for _, test := range cases {
		got, ok := WithoutListEntries(text, spans, jskit.NewSet(test.removed...))
		if !ok || got != test.want {
			t.Errorf("remove %v = %q (%v), want %q", test.removed, got, ok, test.want)
		}
	}
}

func TestWithoutListEntriesEmptiesAListWithTrailingComma(t *testing.T) {
	text := "export { a, b, } // keep"
	got, ok := WithoutListEntries(text, [][2]int{{9, 10}, {12, 13}}, jskit.NewSet(0, 1))
	if !ok || got != "export {  } // keep" {
		t.Fatalf("got %q (%v)", got, ok)
	}
}

func TestWithoutListEntriesRefusesAnythingButCommas(t *testing.T) {
	if _, ok := WithoutListEntries("export { a /* x */, b };", [][2]int{{9, 10}, {19, 20}}, jskit.NewSet(0)); ok {
		t.Fatal("a comment between entries must refuse")
	}
	if _, ok := WithoutListEntries("export { a, b", [][2]int{{9, 10}, {12, 13}}, jskit.NewSet(0, 1)); ok {
		t.Fatal("removing every entry needs the closing brace after the list")
	}
}

func TestWithoutListEntriesUsesUTF16Offsets(t *testing.T) {
	// The first entry holds an astral character, two UTF-16 units wide.
	text := "export { \U0001F600, b };"
	got, ok := WithoutListEntries(text, [][2]int{{9, 11}, {13, 14}}, jskit.NewSet(1))
	if !ok || got != "export { \U0001F600 };" {
		t.Fatalf("got %q (%v)", got, ok)
	}
}

func TestJsDocBlocksOf(t *testing.T) {
	cases := map[string]string{
		"no comment":                  "",
		"/**/ x":                      "",
		"a /** one */ b /** two */":   "/** one */\n/** two */",
		"/** open":                    "",
		"/***/ /** x */":              "/***/\n/** x */",
		"/* plain */ /** doc */ rest": "/** doc */",
	}
	for text, want := range cases {
		if got := jsDocBlocksOf(text); got != want {
			t.Errorf("jsDocBlocksOf(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestMentionedInJsDocRespectsWordBoundaries(t *testing.T) {
	facts := &fileFacts{jsDocText: "/** @param {Foo$} a {@link bar} $baz_ qux */"}
	cases := map[string]bool{"bar": true, "Foo$": true, "Foo": false, "baz_": false, "qux": true, "ba": false}
	for name, want := range cases {
		if got := mentionedInJsDoc(facts, name); got != want {
			t.Errorf("mentionedInJsDoc(%q) = %v, want %v", name, got, want)
		}
	}
	if mentionedInJsDoc(&fileFacts{}, "bar") {
		t.Error("no JSDoc text must not mention anything")
	}
}

func TestUsageIndexFollowsReexports(t *testing.T) {
	files := []string{"index.ts", "a.ts", "b.ts"}
	usages := []model.ModuleUsage{
		{DeclarationUsage: model.DeclarationUsage{Reexports: []model.ModuleReexport{
			{To: "a.ts", Pairs: []model.ReexportPair{{Exported: "alias", Local: "real"}}},
			{To: "b.ts", Star: true},
		}}},
		{},
		{},
	}
	index := createUsageIndex(files, usages)
	index.markImport(model.ModuleImport{To: "index.ts", Names: model.ImportedNames{Names: []string{"alias", "other"}}})
	if !index.isUsed("a.ts", "real") || index.isUsed("a.ts", "alias") {
		t.Error("an aliased re-export must mark the local name")
	}
	if !index.isUsed("b.ts", "alias") || !index.isUsed("b.ts", "other") || index.isUsed("b.ts", "default") {
		t.Error("a star re-export must forward every wanted name")
	}
}

func TestUsageIndexRepeatedNamedReexports(test *testing.T) {
	pairs := make([]model.ReexportPair, minIndexedPairs)
	for position := range pairs {
		pairs[position] = model.ReexportPair{Exported: fmt.Sprintf("api%d", position), Local: fmt.Sprintf("helper%d", position)}
	}
	files := []string{"index.ts", "nested.ts", "star.ts"}
	usages := []model.ModuleUsage{
		{DeclarationUsage: model.DeclarationUsage{Reexports: []model.ModuleReexport{
			{To: "helpers.ts", Pairs: pairs},
			{To: "nested.ts", Pairs: []model.ReexportPair{{Exported: "start", Local: "entry"}}},
			{To: "platform.ts", Pairs: []model.ReexportPair{{Exported: "start", Local: "otherEntry"}}},
			{To: "main.ts", Pairs: []model.ReexportPair{{Exported: "default", Local: "main"}}},
			{To: "all.ts", Namespace: "api"},
			{To: "star.ts", Star: true},
		}}},
		{DeclarationUsage: model.DeclarationUsage{Reexports: []model.ModuleReexport{
			{To: "source.ts", Pairs: []model.ReexportPair{{Exported: "entry", Local: "run"}}},
		}}},
		{DeclarationUsage: model.DeclarationUsage{Reexports: []model.ModuleReexport{{To: "index.ts", Star: true}}}},
	}
	index := createUsageIndex(files, usages)
	for _, pair := range pairs[:minIndexedLookups] {
		index.mark("index.ts", named(pair.Exported))
	}
	index.markImport(model.ModuleImport{To: "index.ts", Names: model.ImportedNames{Names: []string{"start", "default", "api", "unlisted"}}})
	if !index.isUsed("source.ts", "run") || !index.isUsed("platform.ts", "otherEntry") ||
		!index.isUsed("main.ts", "main") || !index.isUsed("all.ts", "default") ||
		!index.isUsed("star.ts", "unlisted") || index.isUsed("star.ts", "default") {
		test.Fatal("repeated imports must preserve aliases, namespace and star semantics across cycles")
	}
	last := pairs[len(pairs)-1]
	if index.isUsed("helpers.ts", last.Local) {
		test.Fatal("unrequested export marked as used")
	}
	index.markEverything("index.ts")
	if !index.isUsed("helpers.ts", last.Local) {
		test.Fatal("namespace import after named imports missed a reexport")
	}
}

func TestUsageIndexEverythingAndThen(t *testing.T) {
	index := createUsageIndex([]string{"a.ts"}, []model.ModuleUsage{{ThenReadsModule: true}})
	index.markImport(model.ModuleImport{To: "a.ts", Names: model.ImportedNames{Names: []string{"then"}}})
	if !index.isUsed("a.ts", "anything") || !index.isUsed("a.ts", "default") {
		t.Error("using then of a module whose then reads this must use every export")
	}
}

func TestWorkspaceResolverPrefersLongestPackageName(t *testing.T) {
	files := map[string]bool{"parent/web/index.ts": true, "parent/web/helper.ts": true, "child/index.ts": true, "declared.ts": true}
	packages := jskit.NewMap[string, string]()
	packages.Set("app", "parent")
	packages.Set("app/web", "child")
	entries := jskit.NewMap[string, string]()
	entries.Set("app/web/explicit", "declared.ts")
	resolver := CreateWorkspaceResolver(files, packages, entries)
	for specifier, want := range map[string]string{
		"app/web":          "child/index.ts",
		"app/web/index":    "child/index.ts",
		"app/web/explicit": "declared.ts",
		"app/web/helper":   "",
	} {
		if got, ok := resolver.ResolveSpecifier(specifier); got != want || ok != (want != "") {
			t.Errorf("%q resolved to %q (%v), want %q", specifier, got, ok, want)
		}
	}
	if !reflect.DeepEqual(resolver.IncompleteDirectories.Values(), []string{"child"}) {
		t.Errorf("incomplete directories = %v", resolver.IncompleteDirectories.Values())
	}
}

func TestWorkspaceResolver(t *testing.T) {
	fileSet := map[string]bool{"packages/ui/src/index.ts": true, "packages/ui/src/button.tsx": true, "packages/core/index.ts": true}
	packages := jskit.NewMap[string, string]()
	packages.Set("@app/ui", "packages/ui")
	packages.Set("@app/core", "packages/core")
	packages.Set("@app/missing", "packages/missing")
	resolver := CreateWorkspaceResolver(fileSet, packages, nil)
	cases := map[string]string{
		"@app/ui":           "packages/ui/src/index.ts",
		"@app/ui/button.js": "packages/ui/src/button.tsx",
		"@app/core":         "packages/core/index.ts",
		"@app/missing":      "",
		"lodash":            "",
	}
	for specifier, want := range cases {
		got, ok := resolver.ResolveSpecifier(specifier)
		if got != want || ok != (want != "") {
			t.Errorf("ResolveSpecifier(%q) = %q (%v), want %q", specifier, got, ok, want)
		}
	}
	if !reflect.DeepEqual(resolver.IncompleteDirectories.Values(), []string{"packages/missing"}) {
		t.Errorf("incomplete directories = %v", resolver.IncompleteDirectories.Values())
	}
}

func TestMakePrivateFixSerialisesInTheOrderOfTheTypeScriptObject(t *testing.T) {
	fix := &MakePrivateFix{
		Changes:                   []model.FixChange{{File: "a.ts", Line: 2, Before: "export { a, b }", After: "export { a }"}},
		RequiresReview:            true,
		Safety:                    model.FixSafetyUnsafe,
		RequiresExplicitSelection: true,
		Note:                      "n",
	}
	encoded, err := fix.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	want := `{"changes":[{"file":"a.ts","line":2,"before":"export { a, b }","after":"export { a }"}],"requiresReview":true,"safety":"unsafe","requiresExplicitSelection":true,"note":"n"}`
	if string(encoded) != want {
		t.Fatalf("got %s", encoded)
	}
}

func TestReadsOfBoundaryHelpers(t *testing.T) {
	if !hasJsxExtension("a/b.TSX") || hasJsxExtension("a/b.ts") || hasJsxExtension("x") {
		t.Error("hasJsxExtension")
	}
	if got := lastTwoSegments("a/b/c"); got != "b/c" {
		t.Errorf("lastTwoSegments = %q", got)
	}
	if got := lastTwoSegments("c"); got != "c" {
		t.Errorf("lastTwoSegments = %q", got)
	}
	if got := sourceExtension.ReplaceAllString("a.js.ts", ""); got != "a.js" {
		t.Errorf("sourceExtension = %q", got)
	}
}
