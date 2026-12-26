package serviceloops

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func arrayType(source *ast.SourceFile, typeNode *ast.Node) string {
	text := fixkit.TextOf(source, typeNode)
	if ast.IsUnionTypeNode(typeNode) || ast.IsFunctionTypeNode(typeNode) {
		return "(" + text + ")[]"
	}
	return text + "[]"
}

func isKeptModifier(kind ast.Kind) bool {
	switch kind {
	case ast.KindPrivateKeyword, ast.KindProtectedKeyword, ast.KindPublicKeyword, ast.KindStaticKeyword:
		return true
	}
	return false
}

func modifiersText(source *ast.SourceFile, declaration *ast.Node) string {
	var parts []string
	if ast.IsFunctionDeclaration(declaration) && hasModifier(declaration, ast.KindExportKeyword) {
		parts = append(parts, "export")
	}
	if modifiers := declaration.Modifiers(); modifiers != nil {
		for _, modifier := range tsx.WithoutReparsed(modifiers.Nodes) {
			if isKeptModifier(modifier.Kind) {
				parts = append(parts, fixkit.TextOf(source, modifier))
			}
		}
	}
	parts = append(parts, "async")
	if ast.IsFunctionDeclaration(declaration) {
		parts = append(parts, "function")
	}
	return strings.Join(parts, " ")
}

// batchSignature is what the batch function's signature changes: its name, the parameter that becomes a list and, when
// typed, what it returns.
type batchSignature struct {
	batchName  string
	itemIndex  int
	listName   string
	typed      bool
	returnType string
}

func signatureText(
	source *ast.SourceFile,
	declaration *ast.Node,
	batched batchSignature,
) string {
	batchName, itemIndex, listName := batched.batchName, batched.itemIndex, batched.listName
	typed, returnType := batched.typed, batched.returnType
	params := tsx.Parameters(declaration)
	parts := make([]string, len(params))
	for i, parameter := range params {
		if i != itemIndex {
			parts[i] = fixkit.TextOf(source, parameter)
		} else if typed && parameter.Type() != nil {
			parts[i] = listName + ": " + arrayType(source, parameter.Type())
		} else {
			parts[i] = listName
		}
	}
	result := ""
	if typed && returnType != "" {
		result = ": Promise<" + returnType + ">"
	}
	return modifiersText(source, declaration) + " " + batchName + "(" + strings.Join(parts, ", ") + ")" + result + " {"
}
