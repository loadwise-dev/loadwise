// Port of lib/performance/frontend/seo/route-metadata.ts.
package frontendseo

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The page comes from its program; layout files are parsed separately so the
// same node checks serve both.
const routeMetadataRuleID = "next-missing-route-metadata"

// Pages share their ancestors' answers until the scan ends.
var segmentDescribedByDirectory = rule.NewKey[*rule.Memo[string, bool]]("R-perf-frontend-seo.segmentDescribedByDirectory")
var tsxExtension = jsre.MustCompile(`\.tsx$`, "i")
var tsExtension = jsre.MustCompile(`\.[cm]?ts$`, "i")

func scriptKind(fileName string) core.ScriptKind {
	if tsxExtension.Test(fileName) {
		return core.ScriptKindTSX
	}
	if tsExtension.Test(fileName) {
		return core.ScriptKindTS
	}
	return core.ScriptKindJSX
}

func exportedDeclarations(sourceFile *ast.SourceFile) map[string]*ast.Node {
	exported := map[string]*ast.Node{}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsExportDeclaration(statement) {
			// export * from can forward metadata this file never names.
			clause := statement.AsExportDeclaration().ExportClause
			if clause == nil || !ast.IsNamedExports(clause) {
				return nil
			}
			for _, specifier := range clause.Elements() {
				exported[specifier.Name().Text()] = specifier
			}
		} else if ast.IsFunctionDeclaration(statement) && statement.Name() != nil && ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) {
			exported[statement.Name().Text()] = statement
		} else if ast.IsVariableStatement(statement) && ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) {
			addExportedVariables(statement, exported)
		}
	}
	return exported
}

func variableDeclarations(statement *ast.Node) []*ast.Node {
	return statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
}

func addExportedVariables(statement *ast.Node, exported map[string]*ast.Node) {
	for _, declaration := range variableDeclarations(statement) {
		if ast.IsIdentifier(declaration.Name()) {
			exported[declaration.Name().Text()] = declaration
		}
	}
}

// A literal names a title or description, or marks the route noindex. A spread,
// call or imported constant is treated as describing the document.
func metadataDescribes(declaration *ast.Node) bool {
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return true
	}
	value := sharedmisc.UnwrapExpression(declaration.Initializer())
	if !ast.IsObjectLiteralExpression(value) {
		return true
	}
	for _, property := range value.Properties() {
		if ast.IsSpreadAssignment(property) {
			return true
		}
		name := property.Name()
		if name != nil && (ast.IsIdentifier(name) || ast.IsStringLiteral(name)) && (name.Text() == "title" || name.Text() == "description") {
			return true
		}
		if ast.IsPropertyAssignment(property) {
			if key, _ := coresyntaxast.StaticPropertyName(name, nil); key == "robots" && robotsNoindex(sharedmisc.UnwrapExpression(property.Initializer())) {
				return true
			}
		}
	}
	return false
}

// A title inside an inline SVG names the graphic, such as a logo, not the document.
func rendersTitleElement(sourceFile *ast.SourceFile) bool {
	var walk func(*ast.Node) bool
	walk = func(node *ast.Node) bool {
		var tag *ast.Node
		if ast.IsJsxElement(node) {
			tag = node.AsJsxElement().OpeningElement.TagName()
		} else if ast.IsJsxSelfClosingElement(node) {
			tag = node.TagName()
		}
		if tag != nil && ast.IsIdentifier(tag) {
			switch tag.Text() {
			case "title":
				return true
			case "svg":
				return false
			}
		}
		return tsx.ForEachChildUntil(node, walk)
	}
	return walk(sourceFile.AsNode())
}

func describesDocument(sourceFile *ast.SourceFile) bool {
	exported := exportedDeclarations(sourceFile)
	if exported == nil || exported["generateMetadata"] != nil {
		return true
	}
	if metadata := exported["metadata"]; metadata != nil && metadataDescribes(metadata) {
		return true
	}
	return rendersTitleElement(sourceFile)
}

func headFileDescribes(fileSystem vfs.FS, fileName string) bool {
	text, ok := fileSystem.ReadFile(fileName)
	if !ok {
		return false
	}
	sourceFile := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)}, text, scriptKind(fileName))
	return reportcontextunit.WithSyntax(func() bool { return describesDocument(sourceFile) })
}

func segmentDescribed(context *rule.Context, directory string) bool {
	memo := segmentDescribedByDirectory.InScan(context.Scan, func() *rule.Memo[string, bool] { return &rule.Memo[string, bool]{} })
	return memo.Get(directory, func() bool {
		for _, name := range []string{"layout", "head"} {
			for _, extension := range []string{"tsx", "ts", "jsx", "js", "mts", "mjs"} {
				if headFileDescribes(context.FS(), tspath.CombinePaths(directory, name+"."+extension)) {
					return true
				}
			}
		}
		return false
	})
}

// A redirect-only page serves no document of its own.
func rendersJsx(component *ast.Node) bool {
	var walk func(*ast.Node) bool
	walk = func(node *ast.Node) bool {
		return ast.IsJsxElement(node) || ast.IsJsxSelfClosingElement(node) || ast.IsJsxFragment(node) || tsx.ForEachChildUntil(node, walk)
	}
	return walk(component)
}

func CheckRouteMetadata(sourceFile *ast.SourceFile, context *rule.Context) {
	route := frontendlifecycle.NextRoute(context.FS(), sourceFile)
	if route == nil || route.Router != "app" || route.AppDirectory == "" || frontendlifecycle.IsPrivateRoute(route) {
		return
	}
	component := frontendlifecycle.DefaultExportedComponent(sourceFile)
	if component == nil || !rendersJsx(component) || describesDocument(sourceFile) {
		return
	}
	directory := tspath.GetDirectoryPath(tspath.GetNormalizedAbsolutePath(system.NormalizeSlashes(sourceFile.FileName()), context.Scan.CurrentDirectory))
	appDirectory := tspath.GetNormalizedAbsolutePath(system.NormalizeSlashes(route.AppDirectory), context.Scan.CurrentDirectory)
	for {
		if segmentDescribed(context, directory) {
			return
		}
		if directory == appDirectory {
			break
		}
		parent := tspath.GetDirectoryPath(directory)
		if parent == directory {
			return
		}
		directory = parent
	}

	// Next rejects metadata exports from a Client Component, so a 'use client' page needs a layout.
	advice := "Export `metadata` (or `generateMetadata`) with a `title` and `description` here, or a `title.template` in the root layout."
	if sharedmisc.HasUseClientDirective(sourceFile) {
		advice = "This page is a Client Component, which cannot export `metadata`: add a `layout` next to it that exports `metadata` (or `generateMetadata`) with a `title` and `description`, or set a `title.template` in the root layout."
	}
	target := component.Name()
	if target == nil {
		target = component
	}
	context.Report(target, routeMetadataRuleID, "This App Router page and every layout above it set no `metadata` or `generateMetadata` title or description, so the route is served without a <title> and search results fall back to text Google picks from the page. "+advice, "", nil)
}
