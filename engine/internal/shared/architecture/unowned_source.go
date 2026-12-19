// Port of lib/maintainability/quality/unowned-source.ts.
package architecture

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/maint/analysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/maintanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

// Code generators (GraphQL codegen, Prisma, OpenAPI clients) write casts and directives the team cannot edit.
var generatedPath = jsre.MustCompile(`(?:(?:^|\/)(?:__generated__|generated[\w-]*|gen)\/)|(?:\.(?:generated|gen)\.[cm]?[jt]sx?$)`, "i")

var declarationFilePath = jsre.MustCompile(`\.d\.[cm]?ts$`, "i")

// Declaration files, generated, vendored and sample code that the type-safety rules leave to their owners.
func IsExcludedSource(file string, sourceFile *ast.SourceFile) bool {
	normalized := system.NormalizeSlashes(file)
	return maintanalysis.IsVendoredOrSamplePath(normalized) ||
		generatedPath.Test(normalized) ||
		declarationFilePath.Test(normalized) ||
		sharedmisc.IsVendoredMinified(file) ||
		analysis.GeneratedSource(sourceFile, file)
}
