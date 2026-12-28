package exposuremass

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// rowFieldsOfFirstFunction runs RowFieldsRead on the first parameter of the first function of the source.
func rowFieldsOfFirstFunction(t *testing.T, source string) (fields []string, ok bool) {
	t.Helper()
	fileSystem := vfstest.FromMap(map[string]string{writesTestFile: source}, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config: tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{writesTestFile},
			tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"}),
		Host:           compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	var function *ast.Node
	tsx.ForEachDescendant(program.GetSourceFile(writesTestFile).AsNode(), func(node *ast.Node) {
		if function == nil && ast.IsArrowFunction(node) {
			function = node
		}
	})
	collected := jskit.NewSet[string]()
	ok = RowFieldsRead(function.Parameters()[0].Name(), function.Body(), collected, typeChecker)
	return collected.Values(), ok
}

func TestRowFieldsRead(t *testing.T) {
	cases := []struct {
		name     string
		source   string
		expected []string
		ok       bool
	}{
		{"reads, writes and presence checks", `(user: any) => { if (!user) return; user.email = 1; return user.name + user.id; }`, []string{"name", "id"}, true},
		{"row handed on whole stops the walk", `(user: any) => { use(user); return user.name; }`, nil, false},
		{"destructured", `({ id, name: label, email = 1 }: any) => id + label`, []string{"id", "name", "email"}, true},
		{"rest keeps every field, after the fields already seen", `({ id, ...rest }: any) => id`, []string{"id"}, false},
		{"undefined comparison", `(user: any) => user == undefined || user !== null ? user.id : 0`, []string{"id"}, true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fields, ok := rowFieldsOfFirstFunction(t, testCase.source)
			if ok != testCase.ok || !slices.Equal(fields, testCase.expected) && !(len(fields) == 0 && len(testCase.expected) == 0) {
				t.Errorf("RowFieldsRead = %q %v, want %q %v", fields, ok, testCase.expected, testCase.ok)
			}
		})
	}
}
