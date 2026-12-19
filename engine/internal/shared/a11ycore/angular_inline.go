// Port of lib/accessibility/angular-inline.ts.
// Finds the inline `template:` strings of Angular @Component decorators in a source file.
package a11ycore

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/a11y"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/template"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// componentOptions returns nil where the TS returns undefined (also for a decorator call without arguments).
func componentOptions(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsDecorator(node) || !ast.IsCallExpression(tsx.Unreparse(node.Expression())) {
		return nil
	}
	call := tsx.Unreparse(node.Expression())
	if name, ok := collections.ImportedName(tsx.Unreparse(call.Expression()), typeChecker, collections.ANGULAR_MODULES); !ok || name != "Component" {
		return nil
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	return arguments[0]
}

// templateLiteral returns nil where the TS returns undefined.
func templateLiteral(options *ast.Node) *ast.Node {
	if !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	for _, property := range options.Properties() {
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		name := property.Name()
		if !(ast.IsIdentifier(name) || ast.IsStringLiteral(name)) || name.Text() != "template" {
			continue
		}
		// A template with `${}` substitutions is not static markup.
		initializer := skipOuterExpressions(property.Initializer())
		if ast.IsStringLiteralLike(initializer) {
			return initializer
		}
		return nil
	}
	return nil
}

func inlineAngularTemplates(sourceFile *ast.SourceFile, file string, typeChecker *checker.Checker) []*template.MarkupDocument {
	documents := []*template.MarkupDocument{}
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		options := componentOptions(node, typeChecker)
		var literal *ast.Node
		if options != nil {
			literal = templateLiteral(options)
		}
		if literal == nil {
			return false
		}
		document := angularLiteralDocument(file, sourceFile, literal)
		if document == nil || options == nil || !ast.IsObjectLiteralExpression(options) {
			return false
		}
		document.ComponentStyles = template.HasComponentStyles(options)
		documents = append(documents, document)
		return false
	}, nil)
	return documents
}

func init() {
	rule.Register(rule.Entry{
		Hook:  a11y.HookDocuments,
		Name:  "angular-inline#inlineAngularTemplates",
		Unit:  unitID,
		Rules: []string{},
		Guard: a11y.HasAngularComponent,
		File: func(context *rule.Context) {
			for _, document := range inlineAngularTemplates(context.File, a11y.RelativeFile(context), context.Checker) {
				a11y.AddDocument(context, document)
			}
		},
	})
}
