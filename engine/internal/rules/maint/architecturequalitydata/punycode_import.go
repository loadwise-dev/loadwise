package architecturequalitydata

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Check the package after loading file facts. A dependency change can affect
// resolution even when the importing source has not changed.
func ContextualizePunycodeImport(files vfs.FS, source *ast.SourceFile, findings []*rule.Finding) {
	if files == nil || len(findings) == 0 || !strings.Contains(source.Text(), "punycode") {
		return
	}
	filename := system.NormalizeSlashes(source.FileName())
	var imported *ast.Node
	for _, statement := range tsx.Statements(source.AsNode()) {
		module, ok := runtimeModuleName(statement, false)
		if !ok {
			continue
		}
		if strings.HasPrefix(module, "node:") {
			return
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
	switch directory {
	case "react", "client", "frontend", "mobile":
	default:
		return
	}
	dependencies := frontendlifecycle.ManifestDependencies(files, root)
	if !dependencies.Has("react-native") || !dependencies.Has("punycode") {
		return
	}
	line, column := tsx.ECMALineAndCharacter(source, tsx.Start(source, imported))
	for index, finding := range findings {
		if finding.RuleID() == "deprecated-node-api" && finding.Line() == line+1 && finding.Column() == column+1 {
			contextual := *finding
			contextual.Object = *finding.Object.Clone()
			findings[index] = contextual.Set("contextualReason", "This React Native project declares a userland punycode dependency. Its UI bundle may resolve the bare import to that package.").
				Set("message", "Check how the bundle resolves punycode. The Node deprecation applies only to the built-in module.")
		}
	}
}
