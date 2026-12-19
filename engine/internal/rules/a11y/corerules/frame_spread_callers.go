// Port of lib/accessibility/frame-spread-callers.ts.
package corerules

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// sites is `Sites`: the opening elements of one file by tag name, in source order.
type sites map[string][]*ast.Node

// importCandidate is `ImportCandidate`.
type importCandidate struct {
	source *ast.SourceFile
	names  []string
}

// callerList is the array `callers` of a CallIndex holds; the entry is stored before it is filled.
type callerList struct {
	openings []*ast.Node
}

// callIndex is `CallIndex`. The TypeScript keeps one per program in a module-level WeakMap; frameSpreadState holds it
// for the length of one frameSpreadFindings call.
type callIndex struct {
	imports map[string][]importCandidate
	sites   map[*ast.SourceFile]sites
	callers map[*ast.Node]*callerList
}

const (
	maxCandidates       = 24
	maxOpenings         = 40
	maxCallerCharacters = 192 * 1024
)

var jsxSource = jsre.MustCompile(`\.[jt]sx$`, "i")
var dependenciesDirectory = jsre.MustCompile(`[/\\]node_modules[/\\]`, "i")
var scriptExtension = jsre.MustCompile(`\.[cm]?[jt]sx?$`, "i")

func moduleStem(moduleName string) string {
	basename := nodeBasename(strings.ReplaceAll(moduleName, "\\", "/"))
	return jskit.ToLowerCase(scriptExtension.Replace(basename, func(match *jsre.Match) string { return "" }))
}

// runtimeImport: ok is false where the TypeScript returns undefined.
func runtimeImport(statement *ast.Node) (key string, names []string, ok bool) {
	if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteral(statement.ModuleSpecifier()) {
		return "", nil, false
	}
	clause := statement.ImportClause()
	if clause == nil || clause.IsTypeOnly() {
		return "", nil, false
	}
	if name := clause.Name(); name != nil {
		names = append(names, name.Text())
	}
	namedBindings := clause.AsImportClause().NamedBindings
	if namedBindings != nil && ast.IsNamedImports(namedBindings) {
		for _, binding := range namedBindings.Elements() {
			if !binding.IsTypeOnly() {
				names = append(names, binding.Name().Text())
			}
		}
	}
	if len(names) > 0 {
		return moduleStem(statement.ModuleSpecifier().Text()), names, true
	}
	return "", nil, false
}

func indexFor(state *frameSpreadState) *callIndex {
	if state.callIndex != nil {
		return state.callIndex
	}
	imports := map[string][]importCandidate{}
	for _, source := range state.program.GetSourceFiles() {
		if source.IsDeclarationFile ||
			tsx.UTF16Len(source.Text()) > maxCallerCharacters ||
			!jsxSource.Test(source.FileName()) ||
			dependenciesDirectory.Test(source.FileName()) ||
			sharedmisc.TestPathKindInProject(state.fileSystem, source.FileName(), nil) != sharedmisc.TestPathNone {
			continue
		}
		for _, statement := range tsx.Statements(source.AsNode()) {
			key, names, ok := runtimeImport(statement)
			if !ok {
				continue
			}
			bucket := imports[key]
			if len(bucket) <= maxCandidates {
				bucket = append(bucket, importCandidate{source: source, names: names})
			}
			imports[key] = bucket
		}
	}
	state.callIndex = &callIndex{imports: imports, sites: map[*ast.SourceFile]sites{}, callers: map[*ast.Node]*callerList{}}
	return state.callIndex
}

func sitesFor(index *callIndex, source *ast.SourceFile) sites {
	if cached, known := index.sites[source]; known {
		return cached
	}
	found := sites{}
	relmisc.WalkNodes(source.AsNode(), func(node *ast.Node) bool {
		if (!ast.IsJsxOpeningElement(node) && !ast.IsJsxSelfClosingElement(node)) || !ast.IsIdentifier(node.TagName()) {
			return false
		}
		text := node.TagName().Text()
		nodes := found[text]
		if len(nodes) <= maxOpenings {
			nodes = append(nodes, node)
		}
		found[text] = nodes
		return false
	}, nil)
	index.sites[source] = found
	return found
}

func appendMatchingOpenings(callers *callerList, siteList sites, names []string, declaration *ast.Node, typeChecker *checker.Checker) {
	for _, name := range names {
		openings := siteList[name]
		if len(openings) > maxOpenings {
			continue
		}
		for _, opening := range openings {
			if ast.IsIdentifier(opening.TagName()) && componentDeclaration(opening.TagName(), typeChecker) == declaration {
				callers.openings = append(callers.openings, opening)
			}
			if len(callers.openings) >= maxOpenings {
				return
			}
		}
	}
}

func discoverFrameCallers(state *frameSpreadState, declaration *ast.Node) []*ast.Node {
	index := indexFor(state)
	if cached, known := index.callers[declaration]; known {
		return cached.openings
	}
	source := ast.GetSourceFileOfNode(declaration)
	stem := moduleStem(source.FileName())
	keys := []string{stem}
	if stem == "index" {
		if directoryStem := moduleStem(nodeDirname(source.FileName())); directoryStem != stem {
			keys = append(keys, directoryStem)
		}
	}
	callers := &callerList{}
	index.callers[declaration] = callers
	for _, key := range keys {
		candidates := index.imports[key]
		if len(candidates) > maxCandidates {
			continue
		}
		for _, entry := range candidates {
			if entry.source == source {
				continue
			}
			appendMatchingOpenings(callers, sitesFor(index, entry.source), entry.names, declaration, state.typeChecker)
			if len(callers.openings) >= maxOpenings {
				return callers.openings
			}
		}
	}
	return callers.openings
}
