package architecturequalitydata

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Check the package after loading file facts. A dependency change can affect
// resolution even when the importing source has not changed.
func ContextualizePunycodeImport(files vfs.FS, source *ast.SourceFile, findings []*rule.Finding) {
	if files == nil || len(findings) == 0 {
		return
	}
	// Run last: the narrower punycode reasons below say more where they apply.
	defer contextualizeBrowserModules(files, source, findings)
	if !strings.Contains(source.Text(), "punycode") {
		return
	}
	filename := system.NormalizeSlashes(source.FileName())
	if contextualizeBundledPunycode(files, source, filename, findings) {
		return
	}
	var imported *ast.Node
	react := false
	for _, statement := range tsx.Statements(source.AsNode()) {
		module, ok := runtimeModuleName(statement, false)
		if !ok {
			continue
		}
		if strings.HasPrefix(module, "node:") {
			return
		}
		if module == "react" && ast.IsImportDeclaration(statement) {
			react = true
		}
		if module == "punycode" && ast.IsImportDeclaration(statement) && statement.ImportClause() != nil {
			imported = statement
		}
	}
	if imported == nil {
		return
	}
	root, found := frontendlifecycle.NearestPackageRoot(files, tspath.GetDirectoryPath(filename))
	if !found {
		return
	}
	directory, _, _ := strings.Cut(strings.TrimPrefix(filename, root+"/"), "/")
	nativeUI := false
	switch directory {
	case "react", "client", "frontend", "mobile":
		nativeUI = true
	}
	webUI := react && strings.HasSuffix(filename, ".tsx")
	if !nativeUI && !webUI {
		return
	}
	dependencies := frontendlifecycle.ManifestDependencies(files, root)
	if !dependencies.Has("punycode") {
		return
	}
	var reason string
	switch {
	case nativeUI && dependencies.Has("react-native"):
		reason = "This React Native project declares a userland punycode dependency. Its UI bundle may resolve the bare import to that package."
	case webUI && dependencies.Has("vite") && dependencies.Has("react-dom") && browserPunycodeCalls(source, imported):
		reason = "This React view only calls punycode after reading window.location. Vite may resolve the bare import to the declared userland package."
	default:
		return
	}
	line, column := tsx.ECMALineAndCharacter(source, tsx.Start(source, imported))
	for index, finding := range findings {
		if finding.RuleID() == "deprecated-node-api" && finding.Line() == line+1 && finding.Column() == column+1 {
			contextual := *finding
			contextual.Object = *finding.Object.Clone()
			findings[index] = contextual.Set("contextualReason", reason).
				Set("message", "Check how the bundle resolves punycode. The Node deprecation applies only to the built-in module.")
		}
	}
}

func contextualizeBundledPunycode(files vfs.FS, source *ast.SourceFile, filename string, findings []*rule.Finding) bool {
	if !slices.ContainsFunc(findings, reportsPunycode) || !bundledIntoExtension(files, source, filename) {
		return false
	}
	for index, finding := range findings {
		if reportsPunycode(finding) && finding.String("contextualReason") == "" {
			// The finding can come from the cache, so the manifest's answer goes on a copy.
			contextual := *finding
			contextual.Object = *finding.Object.Clone()
			findings[index] = contextual.Set("contextualReason", bundledPunycodeReason)
		}
	}
	return true
}

func reportsPunycode(finding *rule.Finding) bool {
	return finding.RuleID() == "deprecated-node-api" && finding.String("message") == punycodeMessage
}

// Vite also supports server rendering. Only contextualize an import when
// every reference is a direct call on a path that already needs the browser.
func browserPunycodeCalls(source *ast.SourceFile, imported *ast.Node) bool {
	clause := imported.ImportClause()
	named := clause.AsImportClause().NamedBindings
	if clause.Name() != nil || named == nil || !ast.IsNamedImports(named) || len(named.Elements()) != 1 {
		return false
	}
	binding := named.Elements()[0]
	member := binding.PropertyNameOrName().Text()
	if member != "toUnicode" && member != "toASCII" {
		return false
	}
	local := binding.Name()
	writes := map[string]bool{}
	var namespaceWrites []*ast.Node
	called, ambiguous := false, false
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if ambiguous {
			return
		}
		if module, ok := runtimeModuleName(node, true); ok && node != imported && analysis.IsNodeBuiltin(module) {
			ambiguous = true
			return
		}
		recordWrite(node, writes, &namespaceWrites)
		if !ast.IsIdentifier(node) || node == local {
			return
		}
		if node.Text() == "window" && declaredIdentifier(node.Parent) == node {
			ambiguous = true
		}
		if node.Text() == local.Text() {
			call := node.Parent
			called = true
			ambiguous = !ast.IsCallExpression(call) || call.Expression() != node || !readsLocationBefore(call)
		}
	})
	return called && !ambiguous && !writes["window"]
}
