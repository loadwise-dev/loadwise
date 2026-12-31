package binder

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/diagnostics"
)

// refuseUnbound is deferred around the binding of a file. A panic of the binder leaves the file bound in part: it is
// reported as one that does not parse, like a file the parser failed on, and the other files of the program are checked.
func refuseUnbound(file *ast.SourceFile) {
	if failure := recover(); failure != nil {
		file.SetDiagnostics([]*ast.Diagnostic{ast.NewDiagnostic(file, core.NewTextRange(0, 0), diagnostics.LoadwiseParserFailed, failure)})
	}
}
