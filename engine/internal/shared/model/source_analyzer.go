// Port of lib/performance/types/source-analyzer.ts.
package model

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

// SourceAnalyzer is one pillar's analysis of a source file, as the scanners run it.
type SourceAnalyzer struct {
	Pillar PillarName
	// AnalyzeFile takes the program, the file and the policy (nil when undefined).
	AnalyzeFile func(program *compiler.Program, sourceFile *ast.SourceFile, policy *rule.Policy) []*rule.Finding
}
