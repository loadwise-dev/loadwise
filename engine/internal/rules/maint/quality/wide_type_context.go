package quality

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Keep the whole declaration visible if even one occurrence widens a value.
func emptyObjectContext(source *ast.SourceFile, nodes []*ast.Node) string {
	if allNodes(nodes, checksEmptyInput) {
		return "The conditional type tests whether an empty input is assignable."
	}
	if allNodes(nodes, func(node *ast.Node) bool { return isDefuDefault(source, node) }) {
		return "An empty entry in Defu's defaults tuple contributes no fields."
	}
	if allNodes(nodes, func(node *ast.Node) bool { return documentsEmptyOption(source, node) }) {
		return "The optional property documents an empty object as a placeholder."
	}
	return ""
}

func checksEmptyInput(node *ast.Node) bool {
	parent := tsx.Parent(node)
	return ast.IsTypeLiteralNode(node) && ast.IsConditionalTypeNode(parent) && parent.AsConditionalTypeNode().CheckType == node
}

// Only Defu's second argument describes defaults. A tuple in a value container
// such as Promise<[{}, Result]> can still admit unintended primitives.
func isDefuDefault(source *ast.SourceFile, node *ast.Node) bool {
	tuple := tsx.Parent(node)
	if !ast.IsTypeLiteralNode(node) || !ast.IsTupleTypeNode(tuple) {
		return false
	}
	reference := tsx.Parent(tuple)
	if !ast.IsTypeReferenceNode(reference) || len(reference.TypeArguments()) != 2 || reference.TypeArguments()[1] != tuple {
		return false
	}
	name := reference.AsTypeReferenceNode().TypeName
	return ast.IsIdentifier(name) && !isBoundTypeParameter(node, name.Text()) && importsDefu(source, name.Text())
}

func importsDefu(source *ast.SourceFile, local string) bool {
	for _, statement := range source.Statements.Nodes {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if declaration.ImportClause == nil || !ast.IsStringLiteral(declaration.ModuleSpecifier) || declaration.ModuleSpecifier.Text() != "defu" {
			continue
		}
		bindings := declaration.ImportClause.AsImportClause().NamedBindings
		if bindings == nil || !ast.IsNamedImports(bindings) {
			continue
		}
		for _, specifier := range bindings.Elements() {
			if specifier.Name().Text() == local && specifier.PropertyNameOrName().Text() == "Defu" {
				return true
			}
		}
	}
	return false
}

var emptyOptionInstruction = jsre.MustCompile(`^//\s*(?:set|pass|supply|use|send)\s+\{\s*\}\s+(?:for now|as a placeholder)\b`, "i")

func documentsEmptyOption(source *ast.SourceFile, node *ast.Node) bool {
	property := tsx.Parent(node)
	if !ast.IsTypeLiteralNode(node) || !ast.IsPropertySignatureDeclaration(property) || property.QuestionToken() == nil {
		return false
	}
	text := source.Text()
	start := tsx.Start(source, property)
	for comment := range scanner.GetLeadingCommentRanges(nil, text, property.Pos()) {
		if tsx.ECMALine(source, comment.End())+1 == tsx.ECMALine(source, start) &&
			strings.TrimSpace(text[comment.End():start]) == "" &&
			emptyOptionInstruction.Test(text[comment.Pos():comment.End()]) {
			return true
		}
	}
	return false
}
