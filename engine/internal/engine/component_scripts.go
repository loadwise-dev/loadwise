package engine

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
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

// componentScriptSkip is what recordSkippedComponent records for a script block that does not parse: the component
// is listed with the first syntax error and only its script blocks are skipped. failed is false when the block parses.
func componentScriptSkip(program *rule.Program, file *ast.SourceFile, component string) (skipped protocol.SkippedFile, note string, failed bool) {
	syntaxErrors := program.TS.GetSyntacticDiagnostics(context.Background(), file)
	if len(syntaxErrors) == 0 {
		return skipped, "", false
	}
	syntaxError := syntaxErrors[0]
	line, character := tsx.ECMALineAndCharacter(file, syntaxError.Pos())
	reason := program.Scan.RelativeToWorkingDirectory(component) + "(" + strconv.Itoa(line+1) + "," + strconv.Itoa(character+1) + "): " + syntaxFailureMessage(file, syntaxError)
	return protocol.SkippedFile{File: component, Reason: reason}, terminalSafe(reason + " Skipped the script blocks of that component."), true
}
