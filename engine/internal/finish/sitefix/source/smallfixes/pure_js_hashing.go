package smallfixes

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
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

func declaresNativeBcrypt(fileName string) bool {
	dir := filepath.Dir(fileName)
	for {
		manifestPath := filepath.Join(dir, "package.json")
		if data, err := os.ReadFile(manifestPath); err == nil {
			var manifest map[string]json.RawMessage
			if json.Unmarshal(data, &manifest) == nil {
				for _, field := range dependencyFields {
					raw, ok := manifest[field]
					if !ok {
						continue
					}
					var deps map[string]any
					if json.Unmarshal(raw, &deps) == nil {
						if _, has := deps["bcrypt"]; has {
							return true
						}
					}
				}
			}
			return false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func switchToNativeBcrypt(input sitefix.Input) *sitefix.Result {
	if input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	if !declaresNativeBcrypt(input.File.Absolute) {
		return nil
	}
	var imports []*ast.Node
	for _, stmt := range source.Statements.Nodes {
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
