// Port of lib/performance/types/source-analyzer.ts.
package model

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
)

// SourceAnalyzer is one pillar's analysis of a source file, as the scanners run it.
type SourceAnalyzer struct {
	Pillar PillarName
	// AnalyzeFile takes the program, the file and the policy (nil when undefined).
	AnalyzeFile func(program *compiler.Program, sourceFile *ast.SourceFile, policy *rule.Policy) []*rule.Finding
}
