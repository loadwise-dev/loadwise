package perfanalysis

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// fallbackProgram is the checker and main.ts of the files, with the decorators Sequelize and Nest sources use.
func fallbackProgram(t *testing.T, files map[string]string) (*ast.SourceFile, *checker.Checker) {
	t.Helper()
	project := testprogram.New(t, files, func(options *core.CompilerOptions) { options.ExperimentalDecorators = core.TSTrue })
	return project.File(t, "main.ts"), project.Checker
}

// testdata/model_fallback_cases.json holds the projects of the TypeScript model fallback tests and, for each, the ORM
// TypeScript assigned to every `receiver.member` access of main.ts.
func TestModelFallbackEqualsTypescriptTests(t *testing.T) {
	content, err := os.ReadFile("testdata/model_fallback_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Files map[string]string `json:"files"`
		Found map[string]string `json:"found"`
	}
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	for index, test := range cases {
		file, typeChecker := fallbackProgram(t, test.Files)
		fileSystem := vfstest.FromMap(map[string]string{}, true)
		found := map[string]string{}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if !ast.IsPropertyAccessExpression(node) {
				return
			}
			if fallback := ModelFallback(fileSystem, node, typeChecker); fallback != nil {
				found[testprogram.Text(file, node)] = string(fallback.Orm)
			}
		})
		if !reflect.DeepEqual(found, test.Found) {
			t.Errorf("case %d: found %v, want %v\n%s", index, found, test.Found, test.Files["main.ts"])
		}
	}
}

func TestTypeFromPackageSurvivesIntersectionsButNotMixedUnions(t *testing.T) {
	file, typeChecker := fallbackProgram(t, map[string]string{
		"main.ts": `import { Client } from 'driver';
declare const extended: Client & { tag: string };
declare const mixed: Client | { tag: string };`,
		"node_modules/driver/index.d.ts":   "export declare class Client { query(): void }",
		"node_modules/driver/package.json": `{"name":"driver","types":"index.d.ts"}`,
	})
	results := []bool{}
	for _, statement := range file.Statements.Nodes {
		if ast.IsVariableStatement(statement) {
			declaration := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
			typ := typeChecker.GetTypeAtLocation(declaration.Name())
			results = append(results, TypeFromPackage(typ, []string{"driver"}, []string{"Client"}))
		}
	}
	if !slices.Equal(results, []bool{true, false}) {
		t.Errorf("from package %v", results)
	}
}

// A manifest shared by two consumers is read once, and a package that is imported keeps the import note.
func TestMissingPackageNotesAcrossWorkspaces(t *testing.T) {
	files := map[string]string{
		"/repo/app/package.json":    `{"dependencies":{"shared":"*"}}`,
		"/repo/worker/package.json": `{"dependencies":{"shared":"*","knex":"*"}}`,
		"/repo/shared/package.json": `{"dependencies":{"app":"*","pg":"*","mongoose":"*"}}`,
	}
	workspace := map[string]string{"app": "/repo/app", "worker": "/repo/worker", "shared": "/repo/shared"}
	entries := []model.ScanEntry{{Config: "/repo/app/tsconfig.json"}, {Config: "/repo/worker/tsconfig.json"}}
	notes := func() []string {
		unresolved := jskit.NewSet[string]()
		unresolved.Add("mongoose")
		return MissingPackageNotes(vfstest.FromMap(files, true), entries, func(string) map[string]string { return workspace }, unresolved)
	}
	want := []string{formatMissingPackagesNote("mongoose"), formatUninstalledDependencyNote("pg"), formatUninstalledDependencyNote("knex")}
	if got := notes(); !slices.Equal(got, want) {
		t.Errorf("notes %q", got)
	}
	files["/repo/shared/package.json"] = "{}"
	want = []string{formatMissingPackagesNote("mongoose"), formatUninstalledDependencyNote("knex")}
	if got := notes(); !slices.Equal(got, want) {
		t.Errorf("notes without the shared dependencies %q", got)
	}
}
