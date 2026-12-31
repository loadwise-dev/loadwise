package engine

import (
	"context"
	"strconv"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The engine's side of the Vue and Svelte script blocks. Node extracts each component's script into a virtual
// TypeScript file, names it among the job's roots and sends its text; Node also moves the findings from the virtual
// file to the component (toComponentFinding).

// componentScriptSuffix ends the name of the virtual file that holds a component's script.
const componentScriptSuffix = ".loadwise-script"

var virtualScriptFile = regexp.MustCompile(`(?i)\.(?:vue|svelte)\.loadwise-script\.tsx?$`)

// componentOfScript is componentOfScript: the component a virtual script was extracted from.
func componentOfScript(fileName string) (component string, isScript bool) {
	if !virtualScriptFile.MatchString(fileName) {
		return "", false
	}
	return fileName[:strings.LastIndex(fileName, componentScriptSuffix)], true
}

// componentScriptSkip is what recordSkippedComponent records for a script block that does not parse: the component
// is listed with the first syntax error and only its script blocks are skipped. failed is false when the block parses.
func componentScriptSkip(program *rule.Program, file *ast.SourceFile, component string) (skipped protocol.SkippedFile, note string, failed bool) {
	syntaxErrors := remainingSyntaxFailures(program.FS, file, program.TS.GetSyntacticDiagnostics(context.Background(), file))
	if len(syntaxErrors) == 0 {
		return skipped, "", false
	}
	syntaxError := syntaxErrors[0]
	line, character := tsx.ECMALineAndCharacter(file, syntaxError.Pos())
	reason := program.Scan.RelativeToWorkingDirectory(component) + "(" + strconv.Itoa(line+1) + "," + strconv.Itoa(character+1) + "): " + syntaxFailureMessage(file, syntaxError)
	return protocol.SkippedFile{File: component, Reason: reason}, system.TerminalSafe(reason + " Skipped the script blocks of that component."), true
}
