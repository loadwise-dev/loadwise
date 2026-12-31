package syntaxops

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/binder"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnosticwriter"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/locale"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type syntaxMessage struct {
	Message string `json:"message"`
	Line    int    `json:"line"`
}

type diagnosticsInput struct {
	File string `json:"file"`
	Text string `json:"text"`
	// Bind also reports the binder's conflicts and second function implementations (fix-safety's bindingMessages).
	Bind bool `json:"bind"`
}

// flattened is ts.flattenDiagnosticMessageText(diagnostic.messageText, ' ').
func flattened(diagnostic *ast.Diagnostic) string {
	return diagnosticwriter.FlattenDiagnosticMessage(diagnosticwriter.WrapASTDiagnostic(diagnostic), " ", locale.Default)
}

func syntaxMessages(source *ast.SourceFile) []syntaxMessage {
	messages := []syntaxMessage{}
	for _, diagnostic := range source.Diagnostics() {
		messages = append(messages, syntaxMessage{flattened(diagnostic), tsx.ECMALine(source, diagnostic.Pos()) + 1})
	}
	return messages
}

func diagnose(input diagnosticsInput) (any, error) {
	source := parse(input.File, input.Text)
	result := map[string]any{"syntax": syntaxMessages(source)}
	if input.Bind {
		result["binding"] = bindingMessages(source)
	}
	return result, nil
}

func bindingMessages(source *ast.SourceFile) []string {
	binder.BindSourceFile(source)
	messages := []string{}
	for _, diagnostic := range source.BindDiagnostics() {
		messages = append(messages, flattened(diagnostic))
	}
	// The binder also merges overloads. Count each extra implementation, excluding signatures.
	implementations := map[*ast.Symbol]ast.Kind{}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if tsx.IsReparsed(node) {
			return false
		}
		switch node.Kind {
		case ast.KindFunctionDeclaration, ast.KindMethodDeclaration, ast.KindConstructor:
			if symbol := node.Symbol(); node.Body() != nil && symbol != nil {
				if kind, seen := implementations[symbol]; seen && kind == node.Kind {
					messages = append(messages, "duplicate implementation of "+implementationName(source, node))
				} else {
					implementations[symbol] = node.Kind
				}
			}
		}
		node.ForEachChild(visit)
		return false
	}
	source.AsNode().ForEachChild(visit)
	return messages
}

func implementationName(source *ast.SourceFile, node *ast.Node) string {
	name := node.Name()
	if name == nil || node.Kind == ast.KindConstructor {
		return "constructor"
	}
	return strings.TrimSpace(source.Text()[scanner.GetTokenPosOfNode(name, source, false):name.End()])
}
