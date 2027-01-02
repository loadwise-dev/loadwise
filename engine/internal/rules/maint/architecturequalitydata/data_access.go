package architecturequalitydata

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const dataAccessMessage = "Project policy allows this database module to be imported only from approved paths. Call the reviewed data-access function exported by an approved module instead of importing the driver here."

var relativeSpecifier = jsre.MustCompile(`^\.{1,2}(?:\/|$)`, "")

func contains(parent string, file string) bool {
	return file == parent || strings.HasPrefix(file, parent+"/")
}

// validateDataAccess (with isDataAccessSection and the policy path regexes) is not ported: it validates the raw
// `dataAccess` config section and throws on invalid values, which happens in Node when the configuration is loaded;
// the engine receives the validated DataAccessPolicy.

// A restricted package also restricts its subpaths, such as pg/lib/client.
func isRestrictedName(modules *jskit.Set[string], name string) bool {
	for prefix := name; prefix != ""; {
		if modules.Has(prefix) {
			return true
		}
		if strings.Contains(prefix, "/") {
			prefix = prefix[:strings.LastIndex(prefix, "/")]
		} else {
			prefix = ""
		}
	}
	return false
}

// A top-level createRequire(import.meta.url) can have any local name. Keep
// independent shadow scopes for each loader and the CommonJS module object.
func runtimeLoaders(sourceFile *ast.SourceFile) func(callee *ast.Node) bool {
	loaders := jskit.NewSet("require")
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			name := declaration.Name()
			if ast.IsIdentifier(name) && maintanalysis.IsFileRequireBinding(name) {
				loaders.Add(name.Text())
			}
		}
	}
	shadows := jskit.NewMap[string, *jskit.Set[*ast.Node]]()
	pending := []*ast.Node{sourceFile.AsNode()}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if ast.IsIdentifier(node) && (node.Text() == "module" || loaders.Has(node.Text())) && architecture.IntroducesBinding(node) &&
			!maintanalysis.IsFileRequireBinding(node) {
			scopes, found := shadows.Get(node.Text())
			if !found {
				scopes = jskit.NewSet[*ast.Node]()
			}
			scopes.Add(architecture.BindingScope(node))
			shadows.Set(node.Text(), scopes)
		}
		tsx.ForEachChild(node, func(child *ast.Node) {
			pending = append(pending, child)
		})
	}
	available := func(name string, node *ast.Node) bool {
		scopes, found := shadows.Get(name)
		return !found || !isShadowed(scopes, node)
	}
	return func(callee *ast.Node) bool {
		callee = sharedmisc.UnwrapExpression(callee)
		if ast.IsIdentifier(callee) {
			return loaders.Has(callee.Text()) && available(callee.Text(), callee)
		}
		if name, ok := coresyntaxast.StaticMemberName(callee); !ok || name != "require" {
			return false
		}
		receiver := sharedmisc.UnwrapExpression(callee.Expression())
		return ast.IsIdentifier(receiver) && receiver.Text() == "module" && available("module", callee)
	}
}

func isShadowed(scopes *jskit.Set[*ast.Node], node *ast.Node) bool {
	for scope := node; scope != nil; scope = tsx.Parent(scope) {
		if scopes.Has(scope) {
			return true
		}
	}
	return false
}

func erasesNamedItems(items []*ast.Node, preserveImports bool) bool {
	// TypeScript elides both empty and type-only named clauses unless imports are preserved.
	if preserveImports {
		return false
	}
	for _, item := range items {
		if !item.IsTypeOnly() {
			return false
		}
	}
	return true
}

// erasesImportClause reports whether an import with only named bindings disappears from the output.
func erasesImportClause(clause *ast.Node, preserveImports bool) bool {
	if clause == nil || clause.Name() != nil {
		return false
	}
	bindings := clause.AsImportClause().NamedBindings
	return bindings != nil && ast.IsNamedImports(bindings) && erasesNamedItems(bindings.Elements(), preserveImports)
}

// Returns the module-name literals a runtime import, re-export, dynamic import or require call
// loads.
func runtimeLiterals(sourceFile *ast.SourceFile, preserveImports bool) []*ast.Node {
	literals := []*ast.Node{}
	var isLoader func(callee *ast.Node) bool
	if strings.Contains(sourceFile.Text(), "require") || strings.Contains(sourceFile.Text(), "createRequire") {
		isLoader = runtimeLoaders(sourceFile)
	}
	pending := []*ast.Node{sourceFile.AsNode()}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if ast.IsModuleDeclaration(node) &&
			(ast.IsStringLiteral(node.Name()) || tsx.HasModifier(node, ast.KindDeclareKeyword)) {
			continue
		}
		tsx.ForEachChild(node, func(child *ast.Node) {
			pending = append(pending, child)
		})
		if ast.IsImportDeclaration(node) {
			declaration := node.AsImportDeclaration()
			clause := declaration.ImportClause
			erased := erasesImportClause(clause, preserveImports)
			if !(clause != nil && clause.IsTypeOnly()) && !erased {
				literals = append(literals, declaration.ModuleSpecifier)
			}
		} else if ast.IsExportDeclaration(node) && !node.IsTypeOnly() {
			declaration := node.AsExportDeclaration()
			clause := declaration.ExportClause
			erased := clause != nil && ast.IsNamedExports(clause) && erasesNamedItems(clause.Elements(), preserveImports)
			if !erased {
				literals = append(literals, declaration.ModuleSpecifier)
			}
		} else if ast.IsImportEqualsDeclaration(node) &&
			!node.IsTypeOnly() &&
			ast.IsExternalModuleReference(node.AsImportEqualsDeclaration().ModuleReference) {
			literals = append(literals, node.AsImportEqualsDeclaration().ModuleReference.Expression())
		} else if ast.IsCallExpression(node) {
			arguments := tsx.Arguments(node)
			if node.Expression().Kind == ast.KindImportKeyword {
				literals = append(literals, firstArgument(arguments))
			} else if len(arguments) == 1 && isLoader != nil && isLoader(node.Expression()) {
				literals = append(literals, arguments[0])
			}
		}
	}
	kept := literals[:0]
	for _, expression := range literals {
		literal := sharedmisc.UnwrapExpression(expression)
		if literal != nil && ast.IsStringLiteralLike(literal) {
			kept = append(kept, literal)
		}
	}
	return kept
}

// firstArgument is `arguments[0]`: nil when undefined.
func firstArgument(arguments []*ast.Node) *ast.Node {
	if len(arguments) == 0 {
		return nil
	}
	return arguments[0]
}

// resolvedLocalTarget returns the project-relative target, or ok=false when the TS returns undefined.
func resolvedLocalTarget(
	literal *ast.Node,
	file string,
	resolve model.SpecifierResolver,
	sourceFile *ast.SourceFile,
) (string, bool) {
	target, resolved := resolve(literal.Text(), sourceFile.FileName(), literal, nil)
	if resolved && target != "" {
		return target, true
	}
	if !relativeSpecifier.Test(literal.Text()) {
		return "", false
	}
	return nodepath.Posix.Normalize(nodepath.Posix.Join(nodepath.Posix.Dirname(file), literal.Text())), true
}

func isWithinAny(paths []string, target string) bool {
	for _, local := range paths {
		if contains(local, target) {
			return true
		}
	}
	return false
}

// CheckDataAccess takes compilerOptions nil for the TS default `{}`.
func CheckDataAccess(
	sourceFile *ast.SourceFile,
	file string,
	resolve model.SpecifierResolver,
	policy *model.DataAccessPolicy,
	compilerOptions *core.CompilerOptions,
) []model.LocatedFinding {
	if compilerOptions == nil {
		compilerOptions = &core.CompilerOptions{}
	}
	if sourceFile.IsDeclarationFile {
		return []model.LocatedFinding{}
	}
	for _, allowed := range policy.AllowedPaths {
		if contains(allowed, file) {
			return []model.LocatedFinding{}
		}
	}
	findings := []model.LocatedFinding{}
	preserveImports := policy.TypescriptExecution == model.TypescriptExecutionNode ||
		architecture.PreservesImportDeclarations(sourceFile, compilerOptions)
	for _, literal := range runtimeLiterals(sourceFile, preserveImports) {
		restricted := isRestrictedName(policy.Modules, literal.Text())
		if !restricted && len(policy.LocalPaths) > 0 {
			target, found := resolvedLocalTarget(literal, file, resolve, sourceFile)
			restricted = found && isWithinAny(policy.LocalPaths, target)
		}
		if !restricted {
			continue
		}
		line, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, literal))
		findings = append(findings, rule.NewFinding(file, line+1, character+1, "data-access-boundary", dataAccessMessage))
	}
	jskit.SortStable(findings, func(left model.LocatedFinding, right model.LocatedFinding) int {
		if left.Line() != right.Line() {
			return left.Line() - right.Line()
		}
		return left.Column() - right.Column()
	})
	return findings
}
