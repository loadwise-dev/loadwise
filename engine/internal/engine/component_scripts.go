package engine

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/protocol"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// The engine's side of the Vue and Svelte script blocks (lib/performance/analysis/component-script-findings.ts). Node
// extracts each component's script into a virtual TypeScript file, names it among the job's roots and sends its text;
// Node also moves the findings from the virtual file to the component (toComponentFinding).

// componentScriptSuffix is scriptSuffix of lib/shared/analysis/component-scripts.ts.
const componentScriptSuffix = ".loadwise-script"

var virtualScriptFile = regexp.MustCompile(`(?i)\.(?:vue|svelte)\.loadwise-script\.tsx?$`)

// componentOfScript is componentOfScript: the component a virtual script was extracted from.
func componentOfScript(fileName string) (component string, isScript bool) {
	if !virtualScriptFile.MatchString(fileName) {
		return "", false
	}
	return fileName[:strings.LastIndex(fileName, componentScriptSuffix)], true
}

// replacementRune stands for a character terminalSafe removes.
const replacementRune = '\uFFFD'

// terminalSafe is terminalSafe of lib/shared/system/terminal-safe.ts: a carriage return inside a line, any other
// control character but a tab or a line break, and the bidirectional controls would let text rewrite the terminal
// line it is printed on.
func terminalSafe(text string) string {
	runes := []rune(text)
	for index, character := range runes {
		switch {
		case character == '\r':
			if index+1 < len(runes) && runes[index+1] != '\n' {
				runes[index] = replacementRune
			}
		case character == '\n' || character == '\t':
		case unicode.Is(unicode.Cc, character) || unicode.Is(unicode.Bidi_Control, character):
			runes[index] = replacementRune
		}
	}
	return string(runes)
}

// skippedComponentScript records a script block that does not parse, as recordSkippedComponent does: the component
// is listed with the first syntax error and only its script blocks are skipped. It reports whether it did.
func skippedComponentScript(outcome *protocol.Outcome, program *rule.Program, file *ast.SourceFile, component string) bool {
	syntaxErrors := program.TS.GetSyntacticDiagnostics(context.Background(), file)
	if len(syntaxErrors) == 0 {
		return false
	}
	syntaxError := syntaxErrors[0]
	line, character := tsx.ECMALineAndCharacter(file, syntaxError.Pos())
	reason := program.Scan.RelativeToWorkingDirectory(component) + "(" + strconv.Itoa(line+1) + "," + strconv.Itoa(character+1) + "): " + syntaxFailureMessage(file, syntaxError)
	skipped := protocol.SkippedFile{File: component, Reason: reason}
	outcome.SkippedFiles = recordSkippedFile(outcome.SkippedFiles, skipped, program, terminalSafe(reason+" Skipped the script blocks of that component."))
	return true
}
