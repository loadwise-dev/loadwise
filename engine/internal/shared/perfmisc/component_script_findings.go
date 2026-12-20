// Port of lib/performance/analysis/component-script-findings.ts.
package perfmisc

import (
	"context"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type componentScriptScan struct {
	Program *compiler.Program
	Source  *ast.SourceFile
	// SkippedFiles is nil where TypeScript has undefined.
	SkippedFiles       *[]model.SkippedFile
	UnresolvedPackages *jskit.Set[string]
	// CurrentDirectory is process.cwd() of the scan (rule.Scan.CurrentDirectory); findings name the component relative to it.
	CurrentDirectory string
}

// ComponentScriptScan is the ComponentScriptScan interface of component-script-findings.ts.
type ComponentScriptScan = componentScriptScan

// AddComponentScriptFindings adds the findings of a component's virtual script to `findings`, moved to the component.
// False for any other source, which the caller analyzes as usual.
func AddComponentScriptFindings(findings *[]*rule.Finding, scan ComponentScriptScan, analyze func(file string) []*rule.Finding) bool {
	component, ok := sharedmisc.ComponentOfScript(scan.Source.FileName())
	if !ok {
		return false
	}
	file := system.RelativeToCurrentDirectory(scan.CurrentDirectory, component)
	syntaxErrors := scan.Program.GetSyntacticDiagnostics(context.Background(), scan.Source)
	if len(syntaxErrors) > 0 {
		syntaxError := syntaxErrors[0]
		line, character := tsx.ECMALineAndCharacter(scan.Source, syntaxError.Pos())
		message := coresyntaxast.SyntaxFailureMessage(scan.Source, syntaxError, nil)
		sharedmisc.RecordSkippedComponent(scan.CurrentDirectory, scan.SkippedFiles, component, file+"("+strconv.Itoa(line+1)+","+strconv.Itoa(character+1)+"): "+message)
		return true
	}
	perfanalysis.CollectUnresolvedPackages(scan.Program, scan.Source, scan.UnresolvedPackages)
	for _, finding := range analyze(file) {
		*findings = append(*findings, sharedmisc.ToComponentFinding(finding, scan.Source.FileName()))
	}
	return true
}
