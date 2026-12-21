package serviceloops

import (
	"path/filepath"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

var (
	relativeSpecRe    = jsre.MustCompile(`^\.\.?(?:\/|$)`, "")
	extStripRe        = jsre.MustCompile(`\.[cm]?[jt]sx?$`, "i")
	resolvedExtension = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}
)

func inImportEdit(source *ast.SourceFile) ([]sitefix.Edit, bool) {
	var typeormImport *ast.Node
	for _, stmt := range source.Statements.Nodes {
		if ast.IsImportDeclaration(stmt) {
			spec := stmt.AsImportDeclaration().ModuleSpecifier
			if ast.IsStringLiteral(spec) && spec.Text() == "typeorm" {
				typeormImport = stmt
				break
			}
		}
	}
	if typeormImport == nil {
		return nil, false
	}
	clause := typeormImport.AsImportDeclaration().ImportClause
	if clause == nil {
		return nil, false
	}
	ic := clause.AsImportClause()
	if ic.IsTypeOnly() || ic.NamedBindings == nil || !ast.IsNamedImports(ic.NamedBindings) {
		return nil, false
	}
	named := ic.NamedBindings.AsNamedImports()
	for _, element := range named.Elements.Nodes {
		spec := element.AsImportSpecifier()
		if spec.Name().Text() == "In" && !spec.IsTypeOnly {
			return nil, true
		}
	}
	if contains(source.AsNode(), func(node *ast.Node) bool {
		return ast.IsIdentifier(node) && node.Text() == "In"
	}) {
		return nil, false
	}
	if len(named.Elements.Nodes) > 0 {
		pos := named.Elements.Nodes[len(named.Elements.Nodes)-1].End()
		return []sitefix.Edit{{Start: pos, End: pos, NewText: ", In"}}, true
	}
	pos := fixkit.Start(source, ic.NamedBindings) + 1
	return []sitefix.Edit{{Start: pos, End: pos, NewText: " In "}}, true
}

func specifierNames(specifier, fromFile, targetFile string) bool {
	if !relativeSpecRe.Test(specifier) {
		return false
	}
	base, err := filepath.Abs(filepath.Join(filepath.Dir(fromFile), specifier))
	if err != nil {
		return false
	}
	target, err := filepath.Abs(targetFile)
	if err != nil {
		return false
	}
	targetLower := strings.ToLower(target)
	stem := extStripRe.Replace(base, func(*jsre.Match) string { return "" })
	if strings.ToLower(base) == targetLower {
		return true
	}
	for _, ext := range resolvedExtension {
		if strings.ToLower(stem+ext) == targetLower || strings.ToLower(filepath.Join(base, "index"+ext)) == targetLower {
			return true
		}
	}
	return false
}

func importBatchEdit(source *ast.SourceFile, name, batchName, calleeFile string) ([]sitefix.Edit, bool) {
	for _, statement := range source.Statements.Nodes {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		spec := statement.AsImportDeclaration().ModuleSpecifier
		if !ast.IsStringLiteral(spec) {
			continue
		}
		clause := statement.AsImportDeclaration().ImportClause
		if clause == nil {
			continue
		}
		ic := clause.AsImportClause()
		if ic.IsTypeOnly() || ic.NamedBindings == nil || !ast.IsNamedImports(ic.NamedBindings) {
			continue
		}
		if !specifierNames(spec.Text(), source.FileName(), calleeFile) {
			continue
		}
		named := ic.NamedBindings.AsNamedImports()
		var element *ast.Node
		for _, candidate := range named.Elements.Nodes {
			if candidate.AsImportSpecifier().Name().Text() == name {
				element = candidate
				break
			}
		}
		if element == nil {
			return nil, false
		}
		es := element.AsImportSpecifier()
		if es.PropertyName != nil || es.IsTypeOnly {
			return nil, false
		}
		for _, candidate := range named.Elements.Nodes {
			if candidate.AsImportSpecifier().Name().Text() == batchName {
				return nil, true
			}
		}
		if fixkit.NameTaken(source, batchName) {
			return nil, false
		}
		return []sitefix.Edit{{Start: element.End(), End: element.End(), NewText: ", " + batchName}}, true
	}
	return nil, false
}

func crossFileImport(callee calleeHelper, call *ast.Node, source *ast.SourceFile, batchName string) ([]sitefix.Edit, bool) {
	declaration := callee.declaration
	if declaration.Parent == nil || !ast.IsSourceFile(declaration.Parent) || !hasModifier(declaration, ast.KindExportKeyword) {
		return nil, false
	}
	if hasModifier(declaration, ast.KindDefaultKeyword) || !ast.IsIdentifier(call.Expression()) {
		return nil, false
	}
	return importBatchEdit(source, call.Expression().Text(), batchName, callee.file.Absolute)
}
