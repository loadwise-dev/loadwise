package a11ycore

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// JSXDocument is jsxDocument(sourceFile, file) without its optional checker and component elements, as the
// a11y-input-missing-autocomplete site fix builds it.
func JSXDocument(sourceFile *ast.SourceFile, file string) *template.MarkupDocument {
	return jsxDocument(sourceFile, file, nil, nil)
}
