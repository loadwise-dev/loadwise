// Port of lib/maintainability/quality/declarative-imports.ts.
package analysis

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// CheckDeclarativeImports reports imports of modules a declarative rule prohibits. file is the reported file name.
func CheckDeclarativeImports(sourceFile *ast.SourceFile, file string, rules []model.DeclarativeImportRule) []*rule.Finding {
	findings := []*rule.Finding{}
	if len(rules) == 0 {
		return findings
	}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if statement.Kind != ast.KindImportDeclaration || !ast.IsStringLiteral(statement.AsImportDeclaration().ModuleSpecifier) {
			continue
		}
		module := statement.AsImportDeclaration().ModuleSpecifier
		for _, declarative := range rules {
			if module.Text() != declarative.Module {
				continue
			}
			line, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, module))
			findings = append(findings, rule.NewFinding(file, line+1, character+1, declarative.RuleID, declarative.Message).
				Set("level", declarative.Level).
				Set("impactLevel", "low"))
		}
	}
	return findings
}
