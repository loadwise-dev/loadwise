// Port of lib/maintainability/quality/unowned-source.ts.
package architecture

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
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
