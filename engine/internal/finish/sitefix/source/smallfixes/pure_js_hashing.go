package smallfixes

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	compatibleBcryptImports = jskit.NewSet("hash", "compare", "genSalt")
	dependencyFields        = []string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies"}
)

func isCompatibleBcryptImport(clause *ast.Node) bool {
	if clause == nil {
		return false
	}
	ic := clause.AsImportClause()
	if ic.IsTypeOnly() {
		return false
	}
	bindings := ic.NamedBindings
	if bindings == nil {
		return ic.Name() != nil
	}
	if ast.IsNamespaceImport(bindings) {
		return ic.Name() == nil
	}
	if ic.Name() != nil {
		return false
	}
	for _, elem := range bindings.AsNamedImports().Elements.Nodes {
		spec := elem.AsImportSpecifier()
		orig := spec.PropertyName
		if orig == nil {
			orig = spec.Name()
		}
		if !compatibleBcryptImports.Has(orig.Text()) {
			return false
		}
	}
	return true
}

// declaresNativeBcrypt: the nearest readable package.json decides, like Node's lookup.
func declaresNativeBcrypt(fileName string) bool {
	for dir := filepath.Dir(fileName); ; dir = filepath.Dir(dir) {
		if manifest := readManifest(filepath.Join(dir, "package.json")); jsv.Truthy(manifest) {
			fields, isObject := manifest.(*jskit.Map[string, any])
			return isObject && slices.ContainsFunc(dependencyFields, func(field string) bool {
				value, _ := fields.Get(field)
				dependencies, isObject := value.(*jskit.Map[string, any])
				return isObject && dependencies.Has("bcrypt")
			})
		}
		if dir == filepath.Dir(dir) {
			return false
		}
	}
}

// readManifest is nil for a file that is missing or does not parse.
func readManifest(file string) any {
	data, err := observed.ReadFile(file)
	if err != nil {
		return nil
	}
	manifest, err := jskit.JSONParse(strings.TrimPrefix(string(data), "\uFEFF"))
	if err != nil {
		return nil
	}
	return manifest
}

// resolvesNativeBcrypt is require.resolve('bcrypt/package.json') from the file's folder.
func resolvesNativeBcrypt(fileName string) bool {
	for dir := filepath.Dir(fileName); ; dir = filepath.Dir(dir) {
		if filepath.Base(dir) != "node_modules" {
			installed, err := observed.Stat(filepath.Join(dir, "node_modules", "bcrypt", "package.json"))
			if err == nil && !installed.IsDir() {
				return true
			}
		}
		if dir == filepath.Dir(dir) {
			return false
		}
	}
}

func switchToNativeBcrypt(input sitefix.Input) *sitefix.Result {
	if input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	if !declaresNativeBcrypt(input.File.Absolute) && !resolvesNativeBcrypt(input.File.Absolute) {
		return nil
	}
	var imports []*ast.Node
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if ast.IsImportDeclaration(stmt) {
			spec := stmt.AsImportDeclaration().ModuleSpecifier
			if ast.IsStringLiteral(spec) && spec.Text() == "bcryptjs" {
				imports = append(imports, stmt)
			}
		}
	}
	if len(imports) != 1 || !isCompatibleBcryptImport(imports[0].AsImportDeclaration().ImportClause) {
		return nil
	}
	specifier := imports[0].AsImportDeclaration().ModuleSpecifier
	specText := fixkit.TextOf(source, specifier)
	quote := specText[:1]
	return &sitefix.Result{
		Edits:          []sitefix.Edit{fixkit.ReplaceNode(source, specifier, quote+"bcrypt"+quote)},
		RequiresReview: true,
		Note:           "Native `bcrypt` is a compiled dependency: install `bcrypt` and `@types/bcrypt` (and remove `bcryptjs`). hash, compare and genSalt behave the same and existing hashes still verify.",
	}
}
