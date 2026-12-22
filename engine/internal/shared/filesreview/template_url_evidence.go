package filesreview

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"strconv"
)

// Component-level script evidence for template URL binding analysis: SvelteKit `$app/*` imports
// (respecting module vs. instance script shadowing) and Vue `useRoute()` bindings.

var sveltePathExports = jskit.NewSet("asset", "assets", "base", "resolve", "resolveRoute")
var vueRouteDeclaration = jsre.MustCompile(`\b(?:const|let|var)\s+([$A-Z_a-z][$\w]*)\s*=\s*useRoute\s*\(\s*\)`, "g")

// ComponentEvidence is the ComponentEvidence interface.
type ComponentEvidence struct {
	IsSvelte         bool
	RouteNames       *jskit.Set[string]
	PathHelpers      *jskit.Set[string]
	SvelteAssetNames *jskit.Set[string]
	SveltePageNames  *jskit.Set[string]
	SvelteBaseNames  *jskit.Set[string]
}

// SvelteScriptBlock is one `<script>` block of a Svelte component, before the TypeScript parse that reads its imports
// and declarations.
type SvelteScriptBlock struct {
	IsModule bool
	Body     string
}

// SvelteScriptObserver is svelteScriptObserver: records the Svelte script blocks a template parse visits, so a caller
// that already parses the markup can hand the evidence pass its blocks instead of tokenizing the file a second time.
// The function is a template.TemplateObservers.Script callback.
func SvelteScriptObserver(blocks *[]SvelteScriptBlock) func(source string, attributes []*template.MarkupAttribute, start int, end int) {
	return func(body string, attributes []*template.MarkupAttribute, _ int, _ int) {
		if slices.ContainsFunc(attributes, func(attribute *template.MarkupAttribute) bool { return attribute.Name == "src" }) {
			return
		}
		isModule := slices.ContainsFunc(attributes, func(attribute *template.MarkupAttribute) bool { return attribute.Name == "module" }) ||
			slices.ContainsFunc(attributes, func(attribute *template.MarkupAttribute) bool {
				return attribute.Name == "context" && attribute.Value.Kind == template.MarkupValueStatic && jskit.Trim(attribute.Value.Text) == "module"
			})
		*blocks = append(*blocks, SvelteScriptBlock{IsModule: isModule, Body: body})
	}
}

func collectBindingNames(binding *ast.Node, names *jskit.Set[string]) {
	if ast.IsIdentifier(binding) {
		names.Add(binding.Text())
		return
	}
	for _, element := range binding.Elements() {
		// Array binding holes are nameless binding elements in typescript-go, omitted expressions in TypeScript.
		if !ast.IsOmittedExpression(element) && element.Name() != nil {
			collectBindingNames(element.Name(), names)
		}
	}
}

func addImportDeclaredNames(clause *ast.Node, names *jskit.Set[string]) {
	if clause.IsTypeOnly() {
		return
	}
	if clause.Name() != nil {
		names.Add(clause.Name().Text())
	}
	bindings := clause.AsImportClause().NamedBindings
	if bindings == nil {
		return
	}
	if ast.IsNamespaceImport(bindings) {
		names.Add(bindings.Name().Text())
		return
	}
	for _, binding := range bindings.Elements() {
		if !binding.IsTypeOnly() {
			names.Add(binding.Name().Text())
		}
	}
}

func scriptDeclaredNames(source *ast.SourceFile) *jskit.Set[string] {
	names := jskit.NewSet[string]()
	for _, statement := range source.Statements.Nodes {
		if ast.IsVariableStatement(statement) {
			for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
				collectBindingNames(declaration.Name(), names)
			}
		} else if (ast.IsFunctionDeclaration(statement) || ast.IsClassDeclaration(statement) || ast.IsEnumDeclaration(statement)) &&
			statement.Name() != nil {
			names.Add(statement.Name().Text())
		} else if ast.IsImportDeclaration(statement) && statement.ImportClause() != nil {
			addImportDeclaredNames(statement.ImportClause(), names)
		}
	}
	return names
}

type namedImport struct {
	module   string
	exported string
	local    string
}

func sourceNamedImports(source *ast.SourceFile) []namedImport {
	imports := []namedImport{}
	for _, statement := range source.Statements.Nodes {
		if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteral(statement.AsImportDeclaration().ModuleSpecifier) {
			continue
		}
		importClause := statement.ImportClause()
		moduleSpecifier := statement.AsImportDeclaration().ModuleSpecifier
		var bindings *ast.Node
		if importClause != nil {
			bindings = importClause.AsImportClause().NamedBindings
		}
		if (importClause != nil && importClause.IsTypeOnly()) || bindings == nil || !ast.IsNamedImports(bindings) {
			continue
		}
		for _, binding := range bindings.Elements() {
			if !binding.IsTypeOnly() {
				imports = append(imports, namedImport{
					module:   moduleSpecifier.Text(),
					exported: binding.PropertyNameOrName().Text(),
					local:    binding.Name().Text(),
				})
			}
		}
	}
	return imports
}

type scriptSource struct {
	isModule bool
	source   *ast.SourceFile
}

func svelteScriptBlocks(file string, text string, collected []SvelteScriptBlock) []scriptSource {
	if !strings.Contains(text, "$app/") {
		return []scriptSource{}
	}
	blocks := collected
	if blocks == nil {
		blocks = collectSvelteScriptBlocks(file, text)
	}
	ordered := []SvelteScriptBlock{}
	for _, block := range blocks {
		if block.IsModule {
			ordered = append(ordered, block)
		}
	}
	for _, block := range blocks {
		if !block.IsModule {
			ordered = append(ordered, block)
		}
	}
	sources := []scriptSource{}
	for index, block := range ordered {
		fileName := tspath.GetNormalizedAbsolutePath(file+"."+strconv.Itoa(index)+".ts", "/")
		sources = append(sources, scriptSource{
			isModule: block.IsModule,
			source:   parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)}, block.Body, core.ScriptKindTS),
		})
	}
	return sources
}

// Standalone fallback when the caller did not collect the blocks while parsing the markup.
func collectSvelteScriptBlocks(file string, text string) (blocks []SvelteScriptBlock) {
	blocks = []SvelteScriptBlock{}
	// Template URL findings can still be contextual when a component's script cannot be parsed.
	defer func() { _ = recover() }()
	template.TemplateDocument(file, text, template.DialectSvelte, &template.TemplateDocumentOptions{
		Observers: &template.TemplateObservers{Script: SvelteScriptObserver(&blocks)},
	})
	return blocks
}

// TemplateUrlEvidenceComponentEvidence is componentEvidence. A nil scriptBlocks is `undefined` (the blocks are
// collected from the file); an empty non-nil slice is "collected, none found".
func TemplateUrlEvidenceComponentEvidence(file string, text string, scriptBlocks []SvelteScriptBlock) ComponentEvidence {
	isSvelte := strings.HasSuffix(jskit.ToLowerCase(file), ".svelte")
	evidence := ComponentEvidence{
		IsSvelte:         isSvelte,
		PathHelpers:      jskit.NewSet[string](),
		SvelteAssetNames: jskit.NewSet[string](),
		SveltePageNames:  jskit.NewSet[string](),
		SvelteBaseNames:  jskit.NewSet[string](),
	}
	if isSvelte {
		for _, block := range svelteScriptBlocks(file, text, scriptBlocks) {
			if !block.isModule {
				forgetRedeclaredNames(evidence, scriptDeclaredNames(block.source).Values())
			}
			for _, imported := range sourceNamedImports(block.source) {
				addSvelteImport(evidence, imported.module, imported.exported, imported.local)
			}
		}
	}
	evidence.RouteNames = jskit.NewSet[string]()
	if !isSvelte {
		for _, match := range vueRouteDeclaration.All(text) {
			evidence.RouteNames.Add(match.Groups[1])
		}
	}
	return evidence
}

// forgetRedeclaredNames drops the names a component's instance script declares again, which hide what a module script
// imported.
func forgetRedeclaredNames(evidence ComponentEvidence, names []string) {
	for _, name := range names {
		evidence.PathHelpers.Delete(name)
		evidence.SvelteAssetNames.Delete(name)
		evidence.SvelteBaseNames.Delete(name)
		evidence.SveltePageNames.Delete(name)
		evidence.SveltePageNames.Delete("$" + name)
	}
}

func addSvelteImport(evidence ComponentEvidence, module string, exported string, local string) {
	if module == "$app/paths" && sveltePathExports.Has(exported) {
		evidence.PathHelpers.Add(local)
	}
	if module == "$app/paths" && exported == "asset" {
		evidence.SvelteAssetNames.Add(local)
	}
	if module == "$app/paths" && (exported == "base" || exported == "assets") {
		evidence.SvelteBaseNames.Add(local)
	}
	if exported == "page" && module == "$app/state" {
		evidence.SveltePageNames.Add(local)
	}
	if exported == "page" && module == "$app/stores" {
		evidence.SveltePageNames.Add("$" + local)
	}
}
