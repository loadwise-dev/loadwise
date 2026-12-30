package frontendseo

// svelte-load-fetch-waterfall: a SvelteKit `load` function awaits one GET before starting another with an
// independent URL, so every navigation to the route pays both round trips in a row.
import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/frontendjsx"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var loadFile = jsre.MustCompile(`^src\/routes\/(?:.*\/)?\+(?:page|layout)(?:\.server)?\.[cm]?[jt]s$`, "i")

// The event's `fetch`: destructured from the first parameter (`{ fetch }`) or read as `event.fetch`. A server
// `load` may also call the global `fetch`.
func isLoadFetch(callee, load *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(callee) {
		if initializer := sharedmisc.ConstInitializer(callee, typeChecker); initializer != nil {
			callee = initializer
		}
	}
	if coresyntaxast.IsUnshadowedGlobal(callee, "fetch", typeChecker) {
		return true
	}
	parameters := tsx.Parameters(load)
	if len(parameters) == 0 {
		return false
	}
	event := parameters[0]
	if ast.IsIdentifier(callee) {
		symbol := typeChecker.GetSymbolAtLocation(callee)
		if symbol == nil || len(symbol.Declarations) == 0 {
			return false
		}
		declaration := symbol.Declarations[0]
		if !ast.IsBindingElement(declaration) || declaration.AsBindingElement().DotDotDotToken != nil ||
			!ast.IsObjectBindingPattern(tsx.Parent(declaration)) || tsx.Parent(tsx.Parent(declaration)) != event {
			return false
		}
		// The event key determines the API even when the local name is different.
		key, known := coresyntaxast.StaticPropertyName(declaration.PropertyNameOrName(), typeChecker)
		return known && key == "fetch"
	}
	member, ok := coresyntaxast.MemberAccess(callee)
	if !ok || member.Name != "fetch" {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(member.Receiver)
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(receiver)
	return symbol != nil && len(symbol.Declarations) != 0 && symbol.Declarations[0] == event
}

func isExported(node *ast.Node) bool {
	return ast.GetCombinedModifierFlags(node)&ast.ModifierFlagsExport != 0
}

func exportsVariable(statement *ast.Node, exportName string) bool {
	for _, declaration := range variableDeclarations(statement) {
		if ast.IsIdentifier(declaration.Name()) && declaration.Name().Text() == exportName && isExported(declaration) {
			return true
		}
	}
	return false
}

// SvelteKit calls only the module's exported `load`; a top-level helper of the same name never runs as one.
func exportedLoadName(sourceFile *ast.SourceFile, includeReexports bool, exportName string) (string, bool) {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsFunctionDeclaration(statement) && statement.Name() != nil && statement.Name().Text() == exportName && isExported(statement) {
			return exportName, true
		}
		if ast.IsVariableStatement(statement) && exportsVariable(statement, exportName) {
			return exportName, true
		}
		if !ast.IsExportDeclaration(statement) {
			continue
		}
		declaration := statement.AsExportDeclaration()
		if declaration.IsTypeOnly || (!includeReexports && declaration.ModuleSpecifier != nil) {
			continue
		}
		if name, found := svelteExportName(declaration.ExportClause, exportName, false); found {
			return name, true
		}
	}
	return "", false
}

func svelteExportName(clause *ast.Node, exportName string, includeTypes bool) (string, bool) {
	if clause == nil || !ast.IsNamedExports(clause) {
		return "", false
	}
	for _, element := range clause.Elements() {
		if element.Name().Text() != exportName || (!includeTypes && element.IsTypeOnly()) {
			continue
		}
		if property := element.AsExportSpecifier().PropertyName; property != nil {
			return property.Text(), true
		}
		return element.Name().Text(), true
	}
	return "", false
}

var reexportExtension = jsre.MustCompile(`\.([cm]?)js$`, "")

func resolveReexportSource(fromFile, specifier string, program *compiler.Program) *ast.SourceFile {
	if !strings.HasPrefix(specifier, ".") {
		return nil
	}
	base := tspath.ResolvePath(tspath.GetDirectoryPath(fromFile), specifier)
	// Event and fetch symbols can only be resolved on nodes bound to this program.
	typed := reexportExtension.Replace(base, func(match *jsre.Match) string {
		prefix, _ := match.Group(1)
		return "." + prefix + "ts"
	})
	if typed != base {
		if target := program.GetSourceFile(typed); target != nil {
			return target
		}
		return program.GetSourceFile(base)
	}
	for _, suffix := range []string{"", ".ts", ".mts", ".js", ".mjs", "/index.ts", "/index.js"} {
		if target := program.GetSourceFile(tspath.NormalizePath(base + suffix)); target != nil {
			return target
		}
	}
	return nil
}

func exportedLoadFunction(sourceFile *ast.SourceFile, program *compiler.Program, exportName string, visited map[string]bool) (fn, anchor *ast.Node) {
	key := tspath.NormalizePath(sourceFile.FileName()) + ":" + exportName
	if visited[key] {
		return nil, nil
	}
	visited[key] = true
	if localName, _ := exportedLoadName(sourceFile, false, exportName); localName != "" {
		return frontendlifecycle.TopLevelFunction(sourceFile, localName), nil
	}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsExportDeclaration(statement) {
			continue
		}
		declaration := statement.AsExportDeclaration()
		specifier := declaration.ModuleSpecifier
		if declaration.IsTypeOnly || specifier == nil || !ast.IsStringLiteralLike(specifier) {
			continue
		}
		name, found := svelteExportName(declaration.ExportClause, exportName, false)
		if !found {
			continue
		}
		target := resolveReexportSource(sourceFile.FileName(), specifier.Text(), program)
		if target == nil {
			continue
		}
		if resolved, _ := exportedLoadFunction(target, program, name, visited); resolved != nil {
			return resolved, statement
		}
	}
	return nil, nil
}

func CheckSvelteLoadWaterfall(sourceFile *ast.SourceFile, context *rule.Context) {
	if !loadFile.Test(frontendlifecycle.PackagePath(context.FS(), sourceFile.FileName())) || !packageDependsOn(context.FS(), sourceFile.FileName(), "@sveltejs/kit") {
		return
	}
	load, anchor := exportedLoadFunction(sourceFile, context.Program.TS, "load", make(map[string]bool))
	if load == nil || load.Body() == nil || !ast.IsBlock(load.Body()) {
		return
	}
	reportContext := context
	if anchor != nil && ast.GetSourceFileOfNode(load) != sourceFile {
		anchored := *context
		anchored.Reporter = func(_ *rule.Context, report rule.Report) {
			context.Report(anchor, report.RuleID, report.Message, report.ContextualReason, report.Details)
		}
		reportContext = &anchored
	}
	frontendjsx.CheckSequentialFetches("This `load` function", load.Body(), reportContext, &frontendjsx.FetchShape{
		RuleID:       "svelte-load-fetch-waterfall",
		IsFetch:      func(callee *ast.Node) bool { return isLoadFetch(callee, load, context.Checker) },
		RootRelative: true,
	})
}
